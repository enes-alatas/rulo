package docker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
)

// Docker gives the host an address on every internal bridge network, so a
// container there reaches whatever the host serves on all its addresses
// without passing the proxy. The isolated gateway mode leaves that address
// out (#2093). Both address families are named: a daemon can be set to give
// every network IPv6 too.
const (
	gatewayModeIPv4 = "com.docker.network.bridge.gateway_mode_ipv4"
	gatewayModeIPv6 = "com.docker.network.bridge.gateway_mode_ipv6"
	gatewayIsolated = "isolated"
)

// isolatedMajor is the first Docker Engine release with the isolated
// gateway mode. An older one ignores the option or refuses it.
const isolatedMajor = 28

// ReachesTheHost reports whether a workstation on an engine at version can
// connect to its host's own services past the egress proxy, for want of the
// isolated gateway mode (#2093). A version it cannot read is not reported,
// as in ForwardsOutsideNames.
func ReachesTheHost(version string) bool {
	release, ok := parseRelease(version)
	return ok && release[0] < isolatedMajor
}

// isolatedGateway is the options that make a new internal network isolated,
// or none on an engine without the mode or with a version it cannot read,
// which it logs once a hub run. A daemon that doesn't answer is an error,
// not an engine without the mode.
func (rt *Runtime) isolatedGateway(ctx context.Context) ([]string, error) {
	version, err := rt.EngineVersion(ctx)
	if err != nil {
		return nil, err
	}
	_, readable := parseRelease(version)
	if readable && !ReachesTheHost(version) {
		return []string{"--opt", gatewayModeIPv4 + "=" + gatewayIsolated, "--opt", gatewayModeIPv6 + "=" + gatewayIsolated}, nil
	}
	rt.hostReachableOnce.Do(func() {
		if !readable {
			slog.Default().Warn("could not read this docker engine's version, so a docker loop may be able to connect to services on this machine that listen on all its addresses, past the egress proxy: "+
				"use Docker Engine 28 or later, or have those services listen on 127.0.0.1", "engine", version)
			return
		}
		slog.Default().Warn("this docker engine lets a docker loop connect to services on this machine that listen on all its addresses, past the egress proxy: "+
			"upgrade to Docker Engine 28 or later and restart the hub, or have those services listen on 127.0.0.1", "engine", version)
	})
	return nil, nil
}

// WarnIfHostReachable logs, at the hub's start, that this engine can't keep
// the host off a loop network. A daemon that isn't up yet is asked again
// when the first network is made or checked.
func (rt *Runtime) WarnIfHostReachable(ctx context.Context) {
	if rt.egressEnabled() {
		_, _ = rt.isolatedGateway(ctx)
	}
}

// IsolateNetworks isolates the networks from before the hub asked for it, at
// the hub's start: a loop's next wake may be never, and its workstation
// runs meanwhile. The fleet's and the teams' hosts and the relay's settings
// are set first, since the proxy is handed them on the way. A hub with no
// network to isolate starts no proxy for it. A hub with no docker loop
// doesn't call it: the wall may be another hub's (SetFleetEgress).
func (rt *Runtime) IsolateNetworks(ctx context.Context) {
	if !rt.egressEnabled() || rt.Available(ctx) != nil {
		return
	}
	networks, err := rt.openNetworks(ctx)
	if err == nil && len(networks) == 0 {
		return
	}
	if err == nil {
		err = rt.ensureEgress(ctx)
	}
	if err != nil {
		slog.Default().Warn("could not isolate the docker loops' networks at the hub's start; the next docker loop's wake tries again", "err", err)
	}
}

// gatewayModeFormat reads a network's name, whether it is internal, and its
// IPv4 gateway mode, which is absent on one made without the option.
const gatewayModeFormat = `{{.Name}} {{.Internal}} {{index .Options "` + gatewayModeIPv4 + `"}}`

// openNetworks names the wall's network and the loop networks of it that the
// host still has an address on and this engine could isolate. Networks from
// before the rename are not among them (RetireLegacyProxy).
func (rt *Runtime) openNetworks(ctx context.Context) ([]string, error) {
	if options, err := rt.isolatedGateway(ctx); err != nil || len(options) == 0 {
		return nil, err
	}
	loopNetworks, err := rt.loopNetworks(ctx)
	if err != nil {
		return nil, err
	}
	var open []string
	for _, network := range append([]string{rt.egressNetwork()}, loopNetworks...) {
		out, err := rt.command(ctx, queryTimeout, "network", "inspect", "--format", gatewayModeFormat, network)
		if networkGone(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		fields := strings.Fields(string(out))
		// one that isn't internal is refused where it is used instead
		if len(fields) >= 2 && fields[1] == "true" && (len(fields) != 3 || fields[2] != gatewayIsolated) {
			open = append(open, network)
		}
	}
	return open, nil
}

// isolateNetworks makes each of openNetworks again as an isolated one. A
// network's options are fixed when it is made, so it is made again under
// its containers (isolateNetwork).
//
// It runs once a hub run, in the first check of the wall that finds the
// proxy up. Every docker turn follows a check, so no turn is in flight for
// it to cut, and a later try could cut one. What fails is logged, stays as
// it was, and is tried again at the hub's next start. The caller holds
// egressMu.
func (rt *Runtime) isolateNetworks(ctx context.Context) {
	if rt.isolationTried.Load() {
		return
	}
	defer rt.isolationTried.Store(true)
	networks, err := rt.openNetworks(ctx)
	failures := []error{err}
	for _, network := range networks {
		if err := rt.isolateNetwork(ctx, network); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", network, err))
		}
	}
	if err := errors.Join(failures...); err != nil {
		slog.Default().Warn("some docker loops can still connect to services on this machine that listen on all its addresses, past the egress proxy: "+
			"the hub could not isolate their networks, and tries again when it next starts", "err", err)
	}
}

// isolateNetwork makes a network of the wall again as an isolated one. Its
// containers are taken off it and put back on, running or stopped, so what
// is installed in them stays. What is running in them stays too, except in a
// workstation under gVisor, which is restarted (connectContainer). A
// connection open across the network is cut. When a step fails they go back
// on the network as it was.
func (rt *Runtime) isolateNetwork(ctx context.Context, network string) error {
	networkLabels := labels("egress=network")
	if loopID, ok := strings.CutPrefix(network, rt.loopNetwork("")); ok {
		networkLabels = rt.loopNetworkLabels(loopID)
	}
	out, err := rt.command(ctx, queryTimeout, "ps", "--all", "--format", `{{.Names}} {{.Label "com.docker.compose.service"}}`, "--filter", "network="+network)
	if err != nil {
		return err
	}
	members := strings.Split(strings.TrimSpace(string(out)), "\n")
	replaceErr := rt.replaceNetwork(ctx, network, members, networkLabels)
	if replaceErr != nil {
		// a no-op when the old network is still there
		if err := rt.createNetwork(ctx, network, nil, networkLabels); err != nil {
			return errors.Join(replaceErr, err)
		}
	}
	if err := errors.Join(replaceErr, rt.rejoinMembers(ctx, network, members)); err != nil {
		return err
	}
	slog.Default().Info("made an egress network again, isolated from the host's own services", "network", network)
	return nil
}

// replaceNetwork takes members off network and makes it again, isolated.
func (rt *Runtime) replaceNetwork(ctx context.Context, network string, members, networkLabels []string) error {
	for _, member := range members {
		name, _, _ := strings.Cut(member, " ")
		if name == "" {
			continue
		}
		if _, err := rt.command(ctx, startTimeout, "network", "disconnect", "--force", network, name); err != nil && !notConnected(err) {
			return err
		}
	}
	if _, err := rt.command(ctx, startTimeout, "network", "rm", network); err != nil && !networkGone(err) {
		return err
	}
	return withPoolRemedy(rt.createInternalNetwork(ctx, network, networkLabels...))
}

// rejoinMembers puts members back on network, the proxy first. The others
// follow only once the proxy's files name the loop at the proxy's new
// address, so a workstation never sends under another loop's (#1737,
// ADR-0064).
func (rt *Runtime) rejoinMembers(ctx context.Context, network string, members []string) error {
	if err := rt.connectProxy(ctx, network); err != nil {
		return err
	}
	if err := rt.catchUpEgressFile(ctx); err != nil {
		return err
	}
	if err := rt.catchUpRelay(ctx); err != nil {
		return err
	}
	var failures []error
	for _, member := range members {
		name, service, _ := strings.Cut(member, " ")
		if name == "" || name == rt.egressContainer() {
			continue
		}
		var options []string
		if service == langfuseService {
			// the name the trace relay reaches it by, as in joinLangfuse
			options = []string{"--alias", langfuseService}
		}
		failures = append(failures, rt.connectContainer(ctx, network, name, options...))
	}
	return errors.Join(failures...)
}

// rejoinLoopNetwork puts a workstation that is on no loop network back on
// its own: one that isolateNetwork took off it and could not put back, or
// was stopped before it did. The network is up, with the proxy on it.
func (rt *Runtime) rejoinLoopNetwork(ctx context.Context, loopID, container string, networks []string) error {
	network := rt.loopNetwork(loopID)
	if !rt.egressEnabled() || slices.Contains(networks, network) {
		return nil
	}
	return rt.connectContainer(ctx, network, container)
}

// connectContainer puts container on network. gVisor reads its networks as
// the container starts and sees none that joins later, so a workstation
// running under it is off while it is connected. A hub stopped in between
// leaves it off, and its loop's next wake starts it.
func (rt *Runtime) connectContainer(ctx context.Context, network, container string, options ...string) error {
	state, err := rt.inspectState(ctx, container)
	if err != nil {
		return err
	}
	restart := state.Running && state.Runtime == gvisorRuntime
	if restart {
		if _, err := rt.command(ctx, startTimeout, "stop", container); err != nil {
			return err
		}
	}
	argv := append([]string{"network", "connect"}, options...)
	if _, err := rt.command(ctx, startTimeout, append(argv, network, container)...); err != nil && !alreadyConnected(err) {
		return err
	}
	if restart {
		_, err = rt.command(ctx, startTimeout, "start", container)
	}
	return err
}
