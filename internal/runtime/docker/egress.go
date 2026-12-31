package docker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/enes-alatas/rulo/internal/egress"
)

// The egress wall (ADR-0028). Workstations sit on an internal network the
// daemon gives no route off; one proxy container bridges it to the outside
// and forwards only allowlisted hosts. Both are fleet infrastructure: ensured
// at every wake, before a workstation is provisioned or started, and never
// removed with a loop.
const (
	egressPort = "3128"

	// egressSpecKey labels a proxy container with the configuration it was
	// created with, under both prefixes (labelFlags).
	egressSpecKey = "egress.spec"

	// egressFileFormat names what the proxy reads from its file. It is in
	// the spec so a proxy from an image that reads another file is replaced
	// rather than kept: the fleet's entries moved into the file with #542,
	// and an older proxy would refuse every one of them, and the file lost
	// its loops' entries with #626, along with the flag that names it. The
	// relay (ADR-0064) added a listener, a tmpfs and a second file, which
	// an older proxy has none of. The file names each loop with #1737, and
	// an older proxy would give every request the fleet's hosts and no
	// loop its team's.
	egressFileFormat = "file:fleet,loops,relay"
)

// The wall is named for the product, not for the image that enforces it
// (ADR-0074): an egress image of either name runs the wall rulo-egress, so
// which image a hub defaults to never moves the wall under a running fleet.
// What follows the product's name in the image's name still names a wall
// of its own: one daemon can carry a production fleet and a test suite's
// fleet at once, and they must not end up sharing a network or reusing each
// other's proxy container.
//
//	spool-egress, rulo-egress  -> network rulo-egress, container rulo-egress-proxy
//	spool-egress-itest         -> network rulo-egress-itest, ...-itest-proxy
//	acme/door:2                -> network rulo-egress-door, ...-door-proxy
func wallName(image string) string {
	base := imageBase(image)
	if suffix, ok := productSuffix(base); ok {
		return "rulo-egress" + suffix
	}
	return "rulo-egress-" + base
}

// legacyWallName is what a hub before the rename named the wall for the
// same image: after the image's own name, which by default was
// spool-egress, with any suffix. So an image of either product name maps
// to spool-egress with its suffix, whichever name this host runs now, and
// any other image keeps its own name. A v0.9 hub's workstations sit behind
// that wall until each moves (leaveLegacyWall).
//
//	spool-egress, rulo-egress  -> spool-egress
//	rulo-egress-itest          -> spool-egress-itest
//	acme/door:2                -> door
//
// until 1.1 (ADR-0074)
func legacyWallName(image string) string {
	base := imageBase(image)
	if suffix, ok := productSuffix(base); ok {
		return "spool-egress" + suffix
	}
	return base
}

// WallNames is the wall a hub with this egress image runs and the one a
// hub before the rename ran for it, so the upgrade can move an operator's
// langfuse.env from the second to the first (#1829).
//
// until 1.1 (ADR-0074)
func WallNames(image string) (wall, legacy string) {
	return wallName(image), legacyWallName(image)
}

// productSuffix is what follows the product's name, under either name, in
// an egress image's base name: "" for spool-egress or rulo-egress itself,
// "-itest" for spool-egress-itest. ok is false for an image of neither.
func productSuffix(base string) (suffix string, ok bool) {
	for _, product := range []string{"rulo-egress", "spool-egress"} {
		if suffix, ok := strings.CutPrefix(base, product); ok && (suffix == "" || strings.HasPrefix(suffix, "-")) {
			return suffix, true
		}
	}
	return "", false
}

// imageBase is an image reference's last path element, without its tag or
// digest.
func imageBase(image string) string {
	name := image
	if slash := strings.LastIndex(name, "/"); slash >= 0 {
		name = name[slash+1:]
	}
	if at := strings.Index(name, "@"); at >= 0 {
		name = name[:at]
	}
	if colon := strings.Index(name, ":"); colon >= 0 {
		name = name[:colon]
	}
	return name
}

func (rt *Runtime) egressNetwork() string   { return wallName(rt.egressImage) }
func (rt *Runtime) egressContainer() string { return wallName(rt.egressImage) + "-proxy" }

// loopNetwork is the internal network a loop's workstation sits on alone
// with the proxy. A workstation keeps the hub's MCP token, which crosses
// its network to the proxy as plain HTTP, so no other workstation may be
// on that network to read it.
//
//	rulo-egress, loop abc   -> network rulo-egress-loop-abc
func (rt *Runtime) loopNetwork(loopID string) string {
	return rt.egressNetwork() + LoopNetworkInfix + loopID
}

// loopNetworkWallKey labels a loop network with the wall it belongs to, so
// a recreated proxy finds every network it must rejoin. It finds them by
// the old label, which networks from before the rename carry too
// (filterLabel).
const loopNetworkWallKey = "egress.wall"

// egressProxyURL is what the exec env points every client at. The name
// resolves on the internal network through docker's own DNS.
func (rt *Runtime) egressProxyURL() string {
	return "http://" + rt.egressContainer() + ":" + egressPort
}

// ensureEgress makes the internal network and the proxy container exist and
// run. Idempotent — it is called on every wake, so a proxy an
// operator removed comes back with the next wake.
//
// A burst of wakes checks it once: the wakes that ask while a check runs
// take its answer.
func (rt *Runtime) ensureEgress(ctx context.Context) error {
	if !rt.egressEnabled() {
		return nil
	}
	_, err := rt.wallChecks.do(ctx, "", func(ctx context.Context) (struct{}, error) { return struct{}{}, rt.checkEgress(ctx) })
	return err
}

// checkEgress is ensureEgress's work, done by one caller at a time.
func (rt *Runtime) checkEgress(ctx context.Context) error {
	rt.egressMu.Lock()
	defer rt.egressMu.Unlock()
	// Its three reads go side by side, and what they found is acted on in
	// order: the network first, since the proxy is provisioned onto it.
	network := make(chan networkRead, 1)
	go func() { network <- rt.readNetwork(ctx, rt.egressNetwork()) }()
	proxy := make(chan stateRead, 1)
	go func() {
		state, err := rt.inspectState(ctx, rt.egressContainer())
		proxy <- stateRead{state, err}
	}()
	imageID, imageErr := rt.imageID(ctx, rt.egressImage)
	// Both reads are taken before either is acted on, so a refused network
	// returns with no docker inspect still running behind it (#1151).
	networkFound, proxyFound := <-network, <-proxy
	if _, err := rt.ensureInternalNetwork(ctx, rt.egressNetwork(), networkFound, labels("egress=network")...); err != nil {
		return err
	}
	if err := rt.ensureEgressProxy(ctx, imageID, imageErr, proxyFound); err != nil {
		return err
	}
	if proxyFound.err == nil {
		rt.relayProxyStarted(proxyFound.state.StartedAt)
	}
	// A hub stopped halfway through isolating the wall's network left the
	// proxy off it.
	if proxyFound.err == nil && !slices.Contains(proxyFound.state.Networks, rt.egressNetwork()) {
		if err := rt.connectProxy(ctx, rt.egressNetwork()); err != nil {
			return err
		}
	}
	rt.isolateNetworks(ctx)
	rt.joinLangfuse(ctx)
	if err := rt.catchUpEgressFile(ctx); err != nil {
		return err
	}
	rt.catchUpRelayOrWarn(ctx)
	return nil
}

// ensureLoopNetwork puts the loop's own network up beside the wall, with
// the proxy on it. The wall is up first.
func (rt *Runtime) ensureLoopNetwork(ctx context.Context, loopID string) error {
	if !rt.egressEnabled() {
		return nil
	}
	// A loop's network is its own, so loops put theirs up side by side; only
	// a check of the wall, which may replace the proxy, waits for them.
	rt.egressMu.RLock()
	defer rt.egressMu.RUnlock()
	network := rt.loopNetwork(loopID)
	members, err := rt.ensureInternalNetwork(ctx, network, rt.readNetwork(ctx, network), rt.loopNetworkLabels(loopID)...)
	if err != nil {
		return withPoolRemedy(err)
	}
	// the read that found the network says whether the proxy is on it, so
	// a wake that finds it there asks docker nothing more (#1133)
	if slices.Contains(members, rt.egressContainer()) {
		return nil
	}
	return rt.connectProxy(ctx, network)
}

// loopNetworkLabels labels a loop's network with its wall and its loop.
func (rt *Runtime) loopNetworkLabels(loopID string) []string {
	return labels("egress=loop-network", loopNetworkWallKey+"="+rt.egressNetwork(), "loop.id="+loopID)
}

// connectProxy attaches the proxy to network, which is all a workstation
// there has to reach it by: the proxy's name resolves on every network it
// is on.
func (rt *Runtime) connectProxy(ctx context.Context, network string) error {
	if _, err := rt.command(ctx, startTimeout, "network", "connect", network, rt.egressContainer()); err != nil && !alreadyConnected(err) {
		return err
	}
	rt.relayMoved()
	rt.egressFileMoved()
	return nil
}

// reconnectLoopNetworks attaches a newly provisioned proxy to every loop
// network of its wall. A running workstation would otherwise lose its way
// out until its own next wake, as one under gVisor does all the same: it
// has the old proxy's address until then (openWayToProxy).
func (rt *Runtime) reconnectLoopNetworks(ctx context.Context) error {
	networks, err := rt.loopNetworks(ctx)
	if err != nil {
		return err
	}
	for _, network := range networks {
		if err := rt.connectProxy(ctx, network); err != nil {
			return err
		}
	}
	return nil
}

// loopNetworks names every loop network of this wall.
func (rt *Runtime) loopNetworks(ctx context.Context) ([]string, error) {
	out, err := rt.command(ctx, queryTimeout, "network", "ls", "--format", "{{.Name}}",
		"--filter", "label="+filterLabel(loopNetworkWallKey+"="+rt.egressNetwork()))
	return strings.Fields(string(out)), err
}

// removeLoopNetwork takes a destroyed loop's network down. The proxy is
// detached first, since docker refuses to remove a network with members.
func (rt *Runtime) removeLoopNetwork(ctx context.Context, loopID string) error {
	if !rt.egressEnabled() {
		return nil
	}
	rt.egressMu.RLock()
	defer rt.egressMu.RUnlock()
	network := rt.loopNetwork(loopID)
	if _, err := rt.command(ctx, startTimeout, "network", "disconnect", "--force", network, rt.egressContainer()); err != nil && !networkGone(err) && !notFound(err) && !notConnected(err) {
		return err
	}
	if err := rt.forgetRelayLoop(ctx, loopID); err != nil {
		return err
	}
	if err := rt.forgetEgressLoop(ctx); err != nil {
		return err
	}
	if _, err := rt.command(ctx, startTimeout, "network", "rm", network); err != nil && !networkGone(err) {
		return err
	}
	return nil
}

// RetireLegacyProxy removes the proxy of the wall a hub before the rename
// put its workstations behind, at the hub's start, whatever its default
// runtime: a hub that runs bare by default can still have docker loops. Nothing updates that
// proxy's allowlist any more, and it holds the relay's ingest key, so a
// workstation still behind it would keep a way out the operator can no
// longer narrow until its loop next wakes, which may be never. Without it
// such a workstation has no way to the internet until the wake that makes
// it again behind this wall (ADR-0074). It can still connect to services
// that listen on all the host's addresses (#2093): its old network is not
// isolated, and the hub a failed upgrade rolls back to needs it as it is,
// since that hub puts no workstation back on a network. No home moves
// here. Best effort: a failure is logged, and the next start tries again.
// A host with no daemon to reach has no proxy to remove, and is not told.
//
// until 1.1 (ADR-0074)
func (rt *Runtime) RetireLegacyProxy(ctx context.Context) {
	legacy := legacyWallName(rt.egressImage)
	if !rt.egressEnabled() || legacy == rt.egressNetwork() || rt.Available(ctx) != nil {
		return
	}
	proxy := legacy + "-proxy"
	if _, err := rt.command(ctx, startTimeout, "rm", "--force", proxy); err != nil && !notFound(err) {
		slog.Default().Warn("could not remove the egress proxy from before the rename", "container", proxy, "err", err)
	}
}

// leaveLegacyWall takes down what is left of the wall a hub before the
// rename put loopID behind, once its workstation sits behind this one: the
// loop's old network, and the old wall's own network once no loop network
// of that wall is left. The old proxy went at the hub's start
// (RetireLegacyProxy), and is removed again here in case something made it
// since. Best effort: what fails is logged and left to the next move.
//
// until 1.1 (ADR-0074)
func (rt *Runtime) leaveLegacyWall(ctx context.Context, loopID string) {
	legacy := legacyWallName(rt.egressImage)
	if !rt.egressEnabled() || legacy == rt.egressNetwork() {
		return
	}
	proxy, network := legacy+"-proxy", legacy+LoopNetworkInfix+loopID
	logFailure := func(step string, err error) {
		slog.Default().Warn("could not take down the wall from before the rename", "step", step, "err", err)
	}
	if _, err := rt.command(ctx, startTimeout, "network", "disconnect", "--force", network, proxy); err != nil && !networkGone(err) && !notFound(err) && !notConnected(err) {
		logFailure("disconnect "+network, err)
		return
	}
	if _, err := rt.command(ctx, startTimeout, "network", "rm", network); err != nil && !networkGone(err) {
		logFailure("remove "+network, err)
		return
	}
	// docker's name filter matches anywhere in the name, so each is checked
	out, err := rt.command(ctx, queryTimeout, "network", "ls", "--format", "{{.Name}}", "--filter", "name="+legacy+"-loop-")
	if err != nil {
		logFailure("list the old loop networks", err)
		return
	}
	for _, left := range strings.Fields(string(out)) {
		if strings.HasPrefix(left, legacy+"-loop-") {
			return
		}
	}
	if _, err := rt.command(ctx, startTimeout, "rm", "--force", proxy); err != nil && !notFound(err) {
		logFailure("remove "+proxy, err)
		return
	}
	_, err = rt.command(ctx, startTimeout, "network", "rm", legacy)
	switch {
	case err == nil:
		slog.Default().Info("took down the egress wall from before the rename", "network", legacy)
	case networkGone(err):
	case activeEndpoints(err):
		// Langfuse's compose file still names it, so it stays until the
		// next upgrade points that file at this wall (joinLangfuse)
		slog.Default().Info("the egress wall from before the rename stays while Langfuse is on it", "network", legacy)
	default:
		logFailure("remove "+legacy, err)
	}
}

// internalNetworkFormat reads whether a network is internal, then the names
// of the containers on it.
const internalNetworkFormat = "{{.Internal}}{{range .Containers}} {{.Name}}{{end}}"

// networkRead is one inspect of a network: out is what internalNetworkFormat
// read, and err why the inspect failed, taken for the network not being
// there.
type networkRead struct {
	out []byte
	err error
}

func (rt *Runtime) readNetwork(ctx context.Context, network string) networkRead {
	out, err := rt.command(ctx, queryTimeout, "network", "inspect", "--format", internalNetworkFormat, network)
	return networkRead{out, err}
}

// ensureInternalNetwork makes network exist, --internal and with labels,
// given what reading it found, and returns the containers already on it:
// none, when it was just made. A network already there under the name is
// refused unless it is internal: one made without --internal, by hand or
// by another tool, would give everything on it a route out that skips the
// proxy.
func (rt *Runtime) ensureInternalNetwork(ctx context.Context, network string, read networkRead, labels ...string) (members []string, err error) {
	if read.err == nil {
		fields := strings.Fields(string(read.out))
		if len(fields) == 0 || fields[0] != "true" {
			return nil, fmt.Errorf("docker network %s is not internal, so it would give a workstation a way out past the egress proxy: "+
				"remove it (docker network rm %s) and the hub recreates it", network, network)
		}
		return fields[1:], nil
	}
	return nil, rt.createInternalNetwork(ctx, network, labels...)
}

// createInternalNetwork makes network, isolated where the engine can
// (isolatedGateway). One made meanwhile by another caller is no error.
func (rt *Runtime) createInternalNetwork(ctx context.Context, network string, labels ...string) error {
	options, err := rt.isolatedGateway(ctx)
	if err != nil {
		return err
	}
	return rt.createNetwork(ctx, network, options, labels)
}

func (rt *Runtime) createNetwork(ctx context.Context, network string, options, labels []string) error {
	argv := append([]string{"network", "create", "--internal"}, options...)
	for _, label := range labels {
		argv = append(argv, "--label", label)
	}
	if _, err := rt.command(ctx, startTimeout, append(argv, network)...); err != nil && !alreadyExists(err) {
		return err
	}
	return nil
}

// stateRead is one inspect of a container's state.
type stateRead struct {
	state *containerState
	err   error
}

// ensureEgressProxy makes the proxy run on the hub's configuration, given
// what the egress image's ID and the proxy's state were read as.
func (rt *Runtime) ensureEgressProxy(ctx context.Context, imageID string, imageErr error, proxy stateRead) error {
	if imageErr != nil && !errors.Is(imageErr, errNotFound) {
		return imageErr
	}
	state, err := proxy.state, proxy.err
	if err == nil && imageID != "" {
		// A proxy running an older configuration — a rebuilt image (#715),
		// or a hub that has moved to another port — is the wrong wall, and
		// its run arguments are fixed at creation. Replacing it is cheap: its
		// one state, the operator's extra hosts, is the hub's to copy back
		// in, and a workstation reconnects to the name. One under gVisor
		// has no way out until its loop's next wake (ADR-0077). With its
		// image gone there is nothing to replace it from, so it is kept.
		if state.EgressSpec != rt.egressSpecHash(imageID) {
			slog.Default().Info("egress proxy configuration changed", "image", rt.egressImage, "id", shortID(imageID))
			if _, rmErr := rt.command(ctx, startTimeout, "rm", "--force", rt.egressContainer()); rmErr != nil && !notFound(rmErr) {
				return rmErr
			}
			return rt.provisionEgressProxyWithFleet(ctx, imageID)
		}
	}
	switch {
	case errors.Is(err, errNotFound):
		return rt.provisionEgressProxyWithFleet(ctx, imageID)
	case err != nil:
		return err
	case state.Paused:
		_, err := rt.command(ctx, startTimeout, "unpause", rt.egressContainer())
		return err
	case state.Running:
		return nil
	default:
		_, err := rt.command(ctx, startTimeout, "start", rt.egressContainer())
		return err
	}
}

// provisionEgressProxyWithFleet provisions a proxy and gives it back the
// operator's extra hosts, which a new container doesn't have.
func (rt *Runtime) provisionEgressProxyWithFleet(ctx context.Context, imageID string) error {
	if err := rt.provisionEgressProxy(ctx, imageID); err != nil {
		return err
	}
	if err := rt.rewriteEgressFile(ctx); err != nil {
		return err
	}
	// a new proxy's tmpfs is empty, so its relay is off until handed
	rt.relayMoved()
	return nil
}

func (rt *Runtime) provisionEgressProxy(ctx context.Context, imageID string) error {
	if _, err := rt.command(ctx, runTimeout, rt.egressRunArgv(imageID)...); err != nil && !nameInUse(err) {
		return withImageRemedy(err, rt.egressImage, false, rt.runName)
	}
	// The run above put the proxy on the internal network only; a second
	// network is a separate call, and it is the one that gives the proxy —
	// and nothing else — a way out.
	if _, err := rt.command(ctx, startTimeout, "network", "connect", "bridge", rt.egressContainer()); err != nil {
		if !alreadyConnected(err) {
			return err
		}
	}
	if err := rt.reconnectLoopNetworks(ctx); err != nil {
		return err
	}
	_, err := rt.command(ctx, startTimeout, "start", rt.egressContainer())
	return err
}

// egressRunArgv provisions the proxy: on the internal network, restarting
// like a workstation does, with the host gateway alias it needs to reach the
// hub's MCP endpoint on the operator's machine (ADR-0026). The spec label
// records imageID, the ID the image has as it is run.
//
// The hub is the one allowlist entry the proxy cannot carry compiled in: it
// lives on the gateway on whatever port the operator gave --mcp-listen, and
// it is permitted on that port alone — otherwise an allowlisted gateway would
// be a tunnel to every port of the operator's own machine, the API port it
// serves the control room on included (ADR-0028, #238).
func (rt *Runtime) egressRunArgv(imageID string) []string {
	argv := []string{
		"run", "--pull=never", "--detach", "--init",
		"--name", rt.egressContainer(),
		"--restart", "unless-stopped",
		"--network", rt.egressNetwork(),
		"--add-host", egress.GatewayHost + ":host-gateway",
		// the relay's file holds the ingest key: in memory, never on disk
		"--tmpfs", relayDir + ":rw,noexec,nosuid,nodev,size=1m,mode=0700",
	}
	argv = append(argv, labelFlags("egress=proxy", egressSpecKey+"="+rt.egressSpecHash(imageID))...)
	argv = append(argv,
		rt.egressImage,
		"--listen", ":"+egressPort,
		"--fleet-file", fleetEgressFile,
		"--relay-listen", ":"+egress.RelayPort,
		"--relay-file", egress.RelayFilePath,
	)
	if allow := rt.egressEntries(); len(allow) > 0 {
		argv = append(argv, "--allow", strings.Join(allow, ","))
	}
	return argv
}

// egressEntries are the allowlist entries the proxy is started with on top
// of its built-in defaults: the hub's MCP port alone. The hub's API port is
// deliberately not among them, and the operator's extra hosts go in the
// proxy's file instead, so changing them recreates nothing (#542).
func (rt *Runtime) egressEntries() []string {
	if gateway := rt.EgressGateway(); gateway != "" {
		return []string{gateway}
	}
	return nil
}

// EgressGateway is the allowlist entry the hub is reached by, the gateway
// on the MCP port, or "" when the wall is down.
func (rt *Runtime) EgressGateway() string {
	if !rt.egressEnabled() || rt.mcpPort == "" {
		return ""
	}
	return egress.GatewayHost + ":" + rt.mcpPort
}

// egressSpecHash identifies the configuration a running proxy was created
// with, so a changed one is noticed and replaced rather than silently kept.
// imageID is the ID the proxy image has now: a rebuild under the same tag
// is a changed configuration too (#715).
func (rt *Runtime) egressSpecHash(imageID string) string {
	spec := append([]string{rt.egressImage, imageID, egressPort, egressFileFormat}, rt.egressEntries()...)
	sum := sha256.Sum256([]byte(strings.Join(spec, "\x00")))
	return hex.EncodeToString(sum[:6])
}

func (rt *Runtime) egressEnabled() bool { return rt.egressImage != "" }

// EgressEnabled reports whether workstation egress runs through the
// allowlist proxy at all (ADR-0028): false when the hub was started without
// an egress image, and every docker loop reaches any host.
func (rt *Runtime) EgressEnabled() bool { return rt.egressEnabled() }

// egressEnv points every client inside the workstation at the proxy. These
// are not credentials, so unlike the loop's own variables they cross in argv
// as KEY=VALUE — nothing here is worth hiding from host `ps`, and a value in
// argv is one fewer thing the exec client's environment has to carry.
//
// NO_PROXY keeps a loop's own local servers direct: a dev server it starts on
// localhost is inside the wall already and has no business going out and back.
func (rt *Runtime) egressEnv() []string {
	if !rt.egressEnabled() {
		return nil
	}
	url := rt.egressProxyURL()
	var argv []string
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
		argv = append(argv, "--env", name+"="+url)
	}
	return append(argv, "--env", "NO_PROXY="+noProxy, "--env", "no_proxy="+noProxy)
}

// noProxy is the hosts a workstation reaches without the proxy.
const noProxy = "localhost,127.0.0.1,::1"

// TraceRelayEnv is what a workstation's session needs to export its traces
// to the trace relay (ADR-0064): the relay's endpoint on the proxy, and the
// proxy named in NO_PROXY, so an exporter that honours HTTP_PROXY doesn't
// send the export through the allowlist, which would refuse it. 2.1.316's
// exporter ignores HTTP_PROXY. It is nil with the wall down: there is no
// relay then.
func (rt *Runtime) TraceRelayEnv() map[string]string {
	if !rt.egressEnabled() {
		return nil
	}
	proxy := rt.egressContainer()
	return map[string]string{
		"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "http://" + proxy + ":" + egress.RelayPort + egress.RelayPath,
		"NO_PROXY":                           noProxy + "," + proxy,
		"no_proxy":                           noProxy + "," + proxy,
	}
}

// networkArgs puts a container behind the wall, on network: a workstation
// on its loop network, a login check on the wall's own. A runtime with no
// egress image configured provisions on the default bridge — the
// pre-ADR-0028 posture, which is what the bare-adjacent "no image built
// yet" case gets.
func (rt *Runtime) networkArgs(network string) []string {
	if !rt.egressEnabled() {
		// the loop reaches the hub's MCP endpoint through the host gateway
		// (ADR-0026); with the wall up, the proxy holds that alias instead
		return []string{"--add-host", "host.docker.internal:host-gateway"}
	}
	return []string{"--network", network}
}

// EgressWall reports the fleet's egress posture for the wirer to log at boot:
// the proxy image (empty when egress is left open) and whether that image
// exists locally. A missing image is a warning rather than a fatal, so the hub
// still starts and the operator is told what to build — but a contained loop
// will not wake until it is there, because provisioning it is the first thing
// a workstation needs.
func (rt *Runtime) EgressWall(ctx context.Context) (image string, ready bool) {
	if !rt.egressEnabled() {
		return "", false
	}
	_, err := rt.command(ctx, queryTimeout, "image", "inspect", rt.egressImage)
	return rt.egressImage, err == nil
}

// alreadyExists and alreadyConnected are the races two orchestrators (or two
// concurrent wakes) can lose harmlessly: the resource is there, which is all
// the caller wanted.
func alreadyExists(err error) bool {
	return strings.Contains(strings.ToLower(err.Error()), "already exists")
}

func alreadyConnected(err error) bool {
	return strings.Contains(strings.ToLower(err.Error()), "already exists in network")
}

// langfuseService is the compose service docker/langfuse/compose.yml runs
// Langfuse's web and ingest under, and the alias the trace relay reaches
// it by on the wall (ADR-0064).
const langfuseService = "langfuse-web"

// joinLangfuse puts an operator's Langfuse, joined to the wall from before
// the rename by its compose file, on this wall too, under the alias the
// relay sends to, so a loop's traces keep arriving. Only the profile's own
// langfuse-web container is joined, and only one already on the old wall,
// where the operator put it: a workstation sits on its own loop network,
// never on the wall itself. It looks at every wall check, since a compose
// up recreates the container on the old wall alone until the next upgrade
// points the compose file at this wall (#1809); one already on this wall
// is left alone. Best effort: a failure is logged, and the next wake tries
// again.
//
// until 1.1 (ADR-0074)
func (rt *Runtime) joinLangfuse(ctx context.Context) {
	legacy, wall := legacyWallName(rt.egressImage), rt.egressNetwork()
	if legacy == wall {
		return
	}
	out, err := rt.command(ctx, queryTimeout, "ps", "--all", "--format", "{{.Names}} {{.Networks}}",
		"--filter", "network="+legacy, "--filter", "label=com.docker.compose.service="+langfuseService)
	if err != nil {
		if !networkGone(err) {
			slog.Default().Warn("could not look for Langfuse on the wall from before the rename", "network", legacy, "err", err)
		}
		return
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		name, networks, _ := strings.Cut(line, " ")
		if name == "" || slices.Contains(strings.Split(networks, ","), wall) {
			continue
		}
		_, err := rt.command(ctx, startTimeout, "network", "connect", "--alias", langfuseService, wall, name)
		switch {
		case err == nil:
			slog.Default().Info("joined Langfuse to the egress wall", "container", name, "network", wall, "from", legacy)
		case alreadyConnected(err):
		default:
			slog.Default().Warn("could not join Langfuse to the egress wall; traces stop until it is",
				"container", name, "network", wall, "err", err)
		}
	}
}

// activeEndpoints recognizes a network removal refused because a container
// is still on the network.
func activeEndpoints(err error) bool {
	return strings.Contains(strings.ToLower(err.Error()), "has active endpoints")
}
