// Command rulo runs the Rulo orchestrator: a fleet of long-running
// Claude Code loops with a web control room and Telegram bridge.
package main

import (
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	// a loop names any zone in a clock-time next-wake, and a host may have
	// no zone files: Go's own copy is the fallback (#1897)
	_ "time/tzdata"

	"github.com/enes-alatas/rulo/internal/attach"
	"github.com/enes-alatas/rulo/internal/bus"
	"github.com/enes-alatas/rulo/internal/claude"
	"github.com/enes-alatas/rulo/internal/datadir"
	"github.com/enes-alatas/rulo/internal/egress"
	"github.com/enes-alatas/rulo/internal/figures"
	"github.com/enes-alatas/rulo/internal/githubapp"
	"github.com/enes-alatas/rulo/internal/httpapi"
	"github.com/enes-alatas/rulo/internal/loop"
	"github.com/enes-alatas/rulo/internal/operator"
	"github.com/enes-alatas/rulo/internal/promptschat"
	"github.com/enes-alatas/rulo/internal/redact"
	"github.com/enes-alatas/rulo/internal/route"
	"github.com/enes-alatas/rulo/internal/runtime"
	"github.com/enes-alatas/rulo/internal/runtime/bare"
	"github.com/enes-alatas/rulo/internal/runtime/docker"
	"github.com/enes-alatas/rulo/internal/sched"
	"github.com/enes-alatas/rulo/internal/store"
	"github.com/enes-alatas/rulo/internal/store/sqlite"
	"github.com/enes-alatas/rulo/internal/surface"
	"github.com/enes-alatas/rulo/internal/surface/outbound"
	"github.com/enes-alatas/rulo/internal/surface/slack"
	"github.com/enes-alatas/rulo/internal/surface/telegram"
	"github.com/enes-alatas/rulo/internal/users"
	"github.com/enes-alatas/rulo/internal/version"
	"github.com/enes-alatas/rulo/web"
)

// redactTTL bounds how long a secret written while the process runs can go
// unredacted. The API refreshes the redactor the moment it writes one, so
// this is only the backstop for a write that forgets to — short enough that
// the window is a blink, long enough that the log's hot path reloads rarely.
const redactTTL = 5 * time.Second

// Set by the linker: `make server` passes git describe, the commit and the
// build time. Empty in a plain `go build`, which internal/version answers
// from what Go recorded in the binary instead.
var (
	buildVersion string
	buildCommit  string
	buildTime    string
)

func main() {
	// `rulo token` prints the operator credential for a data directory and
	// exits: the value is shown once when it is minted, and an operator who
	// did not keep it needs a way back to it that is not reading the file
	// path out of the docs (#239).
	if len(os.Args) > 1 && os.Args[1] == "token" {
		printToken(os.Args[2:])
		return
	}
	// `rulo user` manages the hub's users against its data directory, so
	// it works whether or not the hub is running (ADR-0048).
	if len(os.Args) > 1 && os.Args[1] == "user" {
		os.Exit(userCommand(os.Args[2:], os.Stdout, os.Stderr))
	}
	// `rulo images` prints how to fetch the images a release was built with;
	// the hub itself never pulls (ADR-0052).
	if len(os.Args) > 1 && os.Args[1] == "images" {
		os.Exit(imagesCommand(runName(), os.Args[2:], os.Stdout, os.Stderr))
	}
	// `sudo rulo upgrade` upgrades the hub a systemd unit runs, backed up
	// and rolled back on a failed check (ADR-0057).
	if len(os.Args) > 1 && os.Args[1] == "upgrade" {
		os.Exit(upgradeCommand(os.Args[2:], os.Stdout, os.Stderr))
	}
	// `rulo migrations`, hidden, answers `rulo upgrade` (ADR-0057).
	if len(os.Args) > 1 && os.Args[1] == "migrations" {
		os.Exit(migrationsCommand(os.Args[2:], os.Stdout, os.Stderr))
	}

	// --help names the command as it was run, never the file: the flag
	// package's own header prints os.Args[0] whatever the set is called.
	flag.CommandLine.Init(runName(), flag.ExitOnError)
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "Usage of %s:\n", runName())
		flag.PrintDefaults()
	}
	listen := flag.String("listen", "127.0.0.1:8080", "address to serve the operator's API/UI on; never reachable from a workstation")
	mcpListen := flag.String("mcp-listen", "", "address to serve the loop-facing /mcp endpoint on; the one port of this machine a workstation may reach (#238). Unset: the docker bridge's gateway when it is an address of this machine, else loopback, on --mcp-port (#475)")
	mcpPortFlag := flag.String("mcp-port", "8081", "port of the loop listener when --mcp-listen is unset")
	cloudListen := flag.String("cloud-listen", "", "address to serve the cloud listener on, which loops in Claude Code cloud sessions reach over the internet through a tunnel or TLS proxy in front of it (ADR-0056). Unset: off. A port alone binds loopback")
	trustedHosts := flag.String("trusted-host", "", "comma-separated Host/Origin names this hub also answers to, each \"host\" or \"host:port\" — for a hub reached through a proxy under that proxy's name (ADR-0030)")
	publicURLFlag := flag.String("public-url", "", "the address people open the control room at, such as https://rulo.example.com, which the link to a loop's egress request is built from; unset: the loop points at Settings → Egress instead")
	defaultDir, defaultDirNote := datadir.Default()
	dataDir := flag.String("data-dir", defaultDir, "directory for the database, loop homes and worktrees; unset: ~/.rulo, or ~/.spool when only that one exists")
	claudeBin := flag.String("claude-bin", "claude", "path to the claude binary (bare runtime)")
	hookBin := flag.String("hook-bin", "", "path to "+runName()+"-hook, the PreToolUse hook bare loops run (ADR-0042); unset: the hook next to this binary, under either name")
	langfuseEnv := flag.String("langfuse-env", "", "the hub's Langfuse file, which scripts/langfuse-setup.sh writes: read at start, it turns traces on with its keys, and its absence turns traces it set off (ADR-0064, #1388); unset: docker/langfuse/hub.env in the checkout this binary's bin/ is in")
	githubBin := flag.String("github-bin", "", "path to "+runName()+"-github, the helper that hands a bare loop's git and gh its github-app token (#1054); unset: the helper next to this binary, under either name")
	runtimeChoice := flag.String("runtime", "auto", "default runtime for new loops: auto (docker when the daemon is reachable), docker, or bare")
	allowBare := flag.Bool("allow-bare", false, "let the control room create uncontained bare loops on a hub whose default is docker; implied by --runtime bare (ADR-0017)")
	workstationImage := flag.String("workstation-image", workstationImageFor(runName()), "default image for docker workstations; unset: the one named for the name the hub is run as, or the other name's where only that one is built")
	egressImage := flag.String("egress-image", egressImageFor(runName()), "image for the workstation egress proxy; empty leaves workstation egress open (ADR-0028); unset: the one named for the name the hub is run as, or the other name's where only that one is built")
	egressAllow := flag.String("egress-allow", "", "comma-separated hosts (each \"host\" or \"host:port\") workstations may reach on top of the built-in allowlist; seeds the stored extra hosts on the first start, and the stored list wins after")
	healthSec := flag.Int("workstation-health-sec", 45, "seconds between workstation liveness polls")
	downGraceSec := flag.Int("problem-down-grace-sec", 300, "seconds a workstation stays down before the health check tells the loop's owner (ADR-0053)")
	exitGraceSec := flag.Int("exit-grace-sec", 0, "seconds a claude that has closed its output is given to exit before the hub ends it (0 = the production 30s; tests lengthen it to hold a loop)")
	backgroundHoldSec := flag.Int("background-hold-sec", 0, "seconds an idle loop's process is held open while background commands it started run (0 = the production 4h; tests shorten it, #1709)")
	partials := flag.Bool("partial-messages", true, "stream token deltas to the UI (--include-partial-messages)")
	telegramAPI := flag.String("telegram-api-base", telegram.APIBase, "Telegram Bot API base URL (tests point this at a stand-in server)")
	slackAPI := flag.String("slack-api-base", slack.APIBase, "Slack Web API base URL (tests point this at a stand-in server)")
	cloudAPIFlag := flag.String("cloud-api-base", anthropicAPI, "Anthropic's API base URL, which the Claude proxy forwards contained loops' model requests to, Settings → Cloud lists the account's environments from, and each Claude login's model list is read from (tests point this at a stand-in server); https, or http on loopback")
	githubAPIFlag := flag.String("github-api-base", githubapp.DefaultAPI, "GitHub's REST API base URL, where github-app connections' installation tokens are minted (tests point this at a stand-in server); https, or http on loopback")
	promptsChatFlag := flag.String("prompts-chat-base", "https://"+promptschat.Host, "where the hub fetches the prompts.chat bots and teams an admin imports (tests point this at a stand-in server); https, or http on loopback (ADR-0063)")
	cloudLoopbackAddress := flag.Bool("cloud-loopback-address", false, "accept a plain-HTTP loopback address as the cloud listener's public address (tests only: no cloud session can reach one, though the hub checks it green from itself)")
	cloudStartWithinSec := flag.Int("cloud-start-within-sec", 0, "seconds a cloud start waits for its session to post back before it fails (0 = the production two minutes; tests shorten it)")
	// Temporary, and tests only, until slice 2 of ADR-0059 (#977) removes it
	// and the CLI path is the only one.
	answerTimeoutSec := flag.Int("telegram-answer-timeout-sec", 0, "seconds a Telegram call waits for the Bot API's answer before it is retried on a fresh connection (0 = the production 60s; tests against a stand-in API shorten it)")
	bindSettleSec := flag.Int("telegram-bind-settle-sec", 0, "seconds a newly bound bot waits before it may ingest a group (0 = the production margin; tests against a stand-in API shorten it)")
	figuresRefreshSec := flag.Int("figures-refresh-sec", 0, "seconds between the hub's reads of each loop's figures from Langfuse (0 = the production five minutes; tests shorten it)")
	releaseIntervalSec := flag.Int("release-interval-sec", 0, "seconds between the first turns of the loops a lifted cap lets go (0 = the production 30s; tests shorten it)")
	retentionDays := flag.Int("events-retention-days", 30, "prune raw claude events older than this many days (0 disables; messages and turns are never pruned)")
	forgetSecrets := flag.Bool("forget-secrets", false, "start even though "+sqlite.KeyFile+" is missing or wrong, forgetting every stored secret: connections are revoked, chat bots unbound and the setup-token cleared, to be entered again (ADR-0046). With the right key it changes nothing")
	showVersion := flag.Bool("version", false, "print the build's version and exit")
	flag.Parse()

	// Rulo takes flags, not subcommands, and Go's flag package stops
	// parsing at the first non-flag argument rather than complaining about
	// it. So `spool serve --data-dir /tmp/x` silently discarded every flag
	// after `serve` and ran the *default* fleet: the operator's own, on the
	// default port, minting and printing that fleet's operator token into
	// whatever log the caller was writing (#247). Refusing here is the whole
	// fix for the class, and it has to be here — ahead of every line that
	// opens a directory, binds a port or mints a credential.
	if flag.NArg() > 0 {
		usageError("unknown argument %q — %s takes flags, not subcommands", flag.Arg(0), runName())
	}
	cloudAPI, err := claudeAPIBase(*cloudAPIFlag)
	if err != nil {
		usageError("--cloud-api-base: %v", err)
	}
	publicURL := ""
	if *publicURLFlag != "" {
		if publicURL, err = httpapi.OriginOf(*publicURLFlag); err != nil {
			usageError("--public-url: %v", err)
		}
	}
	if err := httpapi.HTTPSOrLoopback(*promptsChatFlag); err != nil {
		usageError("--prompts-chat-base: %v", err)
	}
	if err := httpapi.HTTPSOrLoopback(*githubAPIFlag); err != nil {
		usageError("--github-api-base: %v", err)
	}

	build := version.Resolve(buildVersion, buildCommit, buildTime)
	build.Name = runName()
	if *showVersion {
		fmt.Println(build.Line(build.Name))
		return
	}

	logTo := slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})
	log := slog.New(logTo)
	slog.SetDefault(log)

	// Which fleet this is, said before the directory is opened and long
	// before a token is minted into it. "Wrong fleet" is then the first line
	// of the log rather than something inferred afterwards from what changed
	// (#247).
	log.Info("fleet", "data", *dataDir)
	if defaultDirNote != "" && !flagPassed("data-dir") {
		// The rename left two places a fleet can be (ADR-0074); which one
		// this start took is the operator's to see, not to infer.
		log.Info("data directory chosen", "data", *dataDir, "note", defaultDirNote)
	}
	// Before anything in the directory is touched: with a database under
	// both names, either pick could start an empty fleet (#1885).
	if err := datadir.OneDB(*dataDir); err != nil {
		log.Error("data dir", "err", err)
		os.Exit(1)
	}

	// The SandboxRuntime seam (ADR-0004): both implementations stay wired —
	// the runtime is a per-loop choice (ADR-0017) — and --runtime only picks
	// which one new loops default to.
	healthInterval := time.Duration(*healthSec) * time.Second
	// An unusable --egress-allow entry would permit nothing and say nothing,
	// leaving a host mysteriously unreachable from inside the wall; the
	// operator hears about it here instead (ADR-0028). The entries are kept
	// canonical, as the stored list they seed is (#542).
	var allowEntries []string
	for _, entry := range splitList(*egressAllow) {
		canonical, err := egress.Canonical(entry)
		if err != nil {
			log.Error("--egress-allow", "err", err)
			os.Exit(1)
		}
		if !slices.Contains(allowEntries, canonical) {
			allowEntries = append(allowEntries, canonical)
		}
	}

	if *mcpListen != "" && flagPassed("mcp-port") {
		log.Error("--mcp-port", "err", "it names the port when --mcp-listen is unset; --mcp-listen already names one")
		os.Exit(1)
	}
	// Every listener is bound here, before anything reads the MCP port, and
	// served later on these very sockets. A port of 0 is then the kernel's
	// choice, made once, and the address the hub reports is the one it holds:
	// nothing is released and bound again, so nothing else on the machine can
	// take a port in between (#344). A port that is taken fails the start.
	apiListener, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Error("--listen", "err", err)
		os.Exit(1)
	}
	// Only a hub whose loops default to docker workstations looks for the
	// bridge: --runtime auto resolves to docker or stops the hub below.
	var bridgeGateway func(context.Context) (string, error)
	if *runtimeChoice != store.RuntimeBare {
		bridgeGateway = docker.New(docker.Options{}).BridgeGateway
	}
	mcpListener, mcpFlagAddr, err := bindLoopListener(context.Background(), log, *listen, *mcpListen, *mcpPortFlag, bridgeGateway)
	if err != nil {
		log.Error("--mcp-listen", "err", err)
		os.Exit(1)
	}
	// The cloud listener is off unless the operator turns it on: it is the
	// one listener meant to face the internet (ADR-0056).
	var cloudListener net.Listener
	cloudAddr := ""
	if *cloudListen != "" {
		cloudFlagAddr, err := cloudListenAddr(*cloudListen)
		if err != nil {
			log.Error("--cloud-listen", "err", err)
			os.Exit(1)
		}
		if cloudListener, err = net.Listen("tcp", cloudFlagAddr); err != nil {
			log.Error("--cloud-listen", "err", err)
			os.Exit(1)
		}
		cloudAddr = boundAddr(cloudFlagAddr, cloudListener)
	}
	apiAddr, mcpAddr := boundAddr(*listen, apiListener), boundAddr(mcpFlagAddr, mcpListener)
	_, mcpPort, _ := net.SplitHostPort(mcpAddr)

	// an image no flag names is the run name's, or the other name's where
	// only that one is on the host (defaultImage)
	imageProbe := docker.New(docker.Options{})
	onHost := func(image string) bool {
		_, err := imageProbe.RepoDigests(context.Background(), image)
		return err == nil
	}
	runAs := runName()
	if !flagPassed("workstation-image") {
		*workstationImage = defaultImage(workstationImageFor(runAs), workstationImageFor(otherName(runAs)), onHost)
	}
	if !flagPassed("egress-image") {
		*egressImage = defaultImage(egressImageFor(runAs), egressImageFor(otherName(runAs)), onHost)
	}
	dockerRuntime := docker.New(docker.Options{
		DefaultImage: *workstationImage,
		EgressImage:  *egressImage,
		MCPPort:      mcpPort,
		Hook:         docker.WorkstationHook,
		RunName:      runAs,
		HealthTTL:    healthCacheTTL(healthInterval),
	})
	hostRuntime := bare.New(*claudeBin)
	hostRuntime.KeepOut(*dataDir)
	if hook := companionBin(*hookBin, "hook"); hook != "" {
		hostRuntime.PinHook(hook)
	} else {
		log.Warn(runAs+"-hook not found: bare loops run without the fleet-rule hook (ADR-0042)", "hook_bin", *hookBin)
	}
	githubHelpers := map[string]loop.GitHubHelper{store.RuntimeDocker: {Path: docker.WorkstationGitHub}}
	if helper := companionBin(*githubBin, "github"); helper == "" {
		log.Warn(runAs+"-github not found: a bare loop holding a github-app gets no token in its git and gh (#1054)", "github_bin", *githubBin)
	} else if ghDir, err := githubLinkDir(*dataDir, helper); err != nil {
		log.Warn(runAs+"-github: a bare loop holding a github-app gets no token in its gh (#1054)", "err", err)
		githubHelpers[store.RuntimeBare] = loop.GitHubHelper{Path: helper}
	} else {
		githubHelpers[store.RuntimeBare] = loop.GitHubHelper{Path: helper, PATH: ghDir + string(os.PathListSeparator) + os.Getenv("PATH")}
	}
	runtimes := map[string]runtime.Runtime{
		store.RuntimeBare:   hostRuntime,
		store.RuntimeDocker: dockerRuntime,
	}

	defaultRuntime, ver := selectDefaultRuntime(log, *runtimeChoice, runtimes)
	switch {
	case ver == "":
		log.Warn("claude version unknown until the workstation image exists — run `make image`, or what `"+runAs+" images` prints (#14)",
			"image", *workstationImage)
	case !containsVersion(ver, claude.TestedVersion):
		log.Warn("claude version differs from the one Rulo was verified against",
			"found", ver, "tested", claude.TestedVersion)
	}
	logImageSource(context.Background(), log, runAs, *workstationImage, dockerRuntime.RepoDigests)
	// A containerized loop reaches the hub at the docker bridge gateway, so a
	// loop listener bound to loopback or to any other one address is the one
	// destination it is allowed and cannot use, and the fleet comes up
	// looking healthy and never wakes. The hub knows both halves here and nowhere earlier — the default
	// runtime is only resolved above. Creating a docker loop is refused for
	// the same reason (#474).
	listenerReachable := func(ctx context.Context) error {
		return loopListenerReachable(ctx, dockerRuntime, mcpListener.Addr().(*net.TCPAddr).IP, mcpPort)
	}
	if defaultRuntime == store.RuntimeDocker {
		if err := listenerReachable(context.Background()); err != nil {
			log.Warn("docker workstations cannot reach the loop listener (#238)", "mcp_listen", mcpAddr, "err", err)
		}
	}
	log.Info("runtime ready", "default", defaultRuntime, "claude_version", ver,
		"rulo_version", build.Version, "commit", build.Commit, "built_at", build.BuiltAt)
	logEgressPosture(log, dockerRuntime)
	// every boot, whatever the default runtime: docker loops can sit behind
	// the old wall on a hub that runs bare by default
	dockerRuntime.RetireLegacyProxy(context.Background())

	if err := datadir.Secure(*dataDir, log); err != nil {
		log.Error("data dir", "err", err)
		os.Exit(1)
	}
	// After the directory is private, before anything serves: a token minted
	// into a world-readable directory would be everyone's.
	operatorToken, minted, err := operator.Load(*dataDir)
	if err != nil {
		log.Error("operator token", "err", err)
		os.Exit(1)
	}
	if minted {
		// Straight to stdout, once, and never again. The log goes through
		// redaction and into files an operator shares; this is the one place
		// the value is meant to be read by a person.
		fmt.Printf("\nOperator token (this is the only time it is shown):\n\n    %s\n\n"+
			"It is for scripts and the API; the control room signs in with a username and password.\n`%s token --data-dir %s` prints it again.\n\n",
			operatorToken, runName(), *dataDir)
	}

	dbPath := datadir.DBPath(*dataDir)
	log.Info("database", "path", dbPath)
	db, forgot, err := openDB(dbPath, *forgetSecrets)
	if errors.Is(err, sqlite.ErrKeyLost) || errors.Is(err, sqlite.ErrKeyMismatch) {
		// The secrets are sealed under a key this start doesn't have
		// (ADR-0046): only the operator can bring it back, or give them up.
		log.Error("open db", "err", err,
			"fix", "restore "+sqlite.KeyFile+" into "+*dataDir+" from wherever you keep it, or start once with --forget-secrets to give up every stored secret and enter them again")
		os.Exit(1)
	}
	if err != nil {
		log.Error("open db", "err", err)
		os.Exit(1)
	}
	if forgot {
		log.Warn("the stored secrets were sealed under a lost key and are forgotten: connections are revoked, chat bots unbound and the setup-token cleared; enter again the ones still needed",
			"key", filepath.Join(*dataDir, sqlite.KeyFile))
	}
	defer db.Close()
	// Again, now that the database and its WAL sidecars exist: the first call
	// had to run before the open, to create the directory private, and on a
	// first run there was nothing inside it yet to narrow. Secure only ever
	// removes permission bits, so running it twice costs a stat apiece.
	if err := datadir.Secure(*dataDir, log); err != nil {
		log.Error("data dir", "err", err)
		os.Exit(1)
	}
	logUnclaimedOwners(context.Background(), db, log)

	// A hub with no users yet, a fresh one or the first start of one from
	// before users existed, gets owner admin (ADR-0048). Its one-time
	// password goes to stdout once, beside the operator token, for the same
	// reason: the log is redacted and shared, and this is read by a person.
	hubUsers := &users.Users{Store: db}
	if password, err := hubUsers.Bootstrap(context.Background()); err != nil {
		log.Error("users", "err", err)
		os.Exit(1)
	} else if password != "" {
		fmt.Printf("\nUser %q, one-time password (this is the only time it is shown):\n\n    %s\n\n"+
			"It must be changed at first sign-in. `%s user reset %s --data-dir %s` prints a new one.\n\n",
			users.AdminName, password, runName(), users.AdminName, *dataDir)
	}

	// The operator's extra egress hosts (#542): --egress-allow seeds the
	// stored list on the first start, and the list /api/settings/egress
	// edits wins from then on. The proxy takes it at the first docker wake,
	// which writes the proxy's file whatever a previous run left in it.
	egressHosts, seeded, err := httpapi.SeedEgressHosts(context.Background(), db.Settings(), allowEntries)
	if err != nil {
		log.Error("egress hosts", "err", err)
		os.Exit(1)
	}
	// Before #542 the flag was the whole list, so an operator narrowing it
	// at the terminal expects that to cut a host. It no longer does, and
	// the terminal is where they need to hear it.
	if !seeded && flagPassed("egress-allow") && !slices.Equal(allowEntries, egressHosts) {
		log.Warn("--egress-allow differs from the stored extra egress hosts; the stored list is in force, edit it through /api/settings/egress",
			"flag", allowEntries, "in_force", egressHosts)
	}
	// A host stored before the allowlist refused its kind permits nothing
	// now, an IP literal included (#901). It stays on the list until an
	// admin removes it, so the terminal says why it no longer works.
	for _, entry := range egressHosts {
		if err := egress.Validate(entry); err != nil {
			log.Warn("a stored extra egress host is refused and permits nothing; remove it through /api/settings/egress", "err", err)
		}
	}
	if len(egressHosts) > 0 {
		log.Info("extra egress hosts", "hosts", egressHosts)
	}
	if err := dockerRuntime.SetFleetEgress(context.Background(), egressHosts); err != nil {
		log.Error("egress hosts", "err", err)
		os.Exit(1)
	}
	// Each team's extra egress hosts, for its docker loops alone (#1737);
	// the proxy takes them with the fleet's at the first docker wake.
	teamEgress, err := httpapi.TeamEgressByLoop(context.Background(), db.Teams())
	if err != nil {
		log.Error("team egress hosts", "err", err)
		os.Exit(1)
	}
	if err := dockerRuntime.SetTeamEgress(context.Background(), teamEgress); err != nil {
		log.Error("team egress hosts", "err", err)
		os.Exit(1)
	}
	// The trace relay's settings (ADR-0064), before any loop wakes or is
	// removed: a proxy that outlived the last hub keeps its tmpfs, and a
	// removal waits for the relay to forget the loop only once the runtime
	// has been given settings (#1296). A failed hand-over is retried at the
	// next wake. The hub's Langfuse file is read first, before the
	// redactor's first load below, which takes its keys (#1388).
	langfuseFile := langfuseEnvPath(*langfuseEnv)
	langfuse, cleared, err := loop.ApplyLangfuseFile(context.Background(), db.Settings(), langfuseFile)
	if errors.Is(err, loop.ErrLangfuseFileUnreadable) {
		// the stored settings stay in force, as they were
		log.Warn("the hub's Langfuse file is not read; the stored Langfuse settings stay", "err", err)
		langfuse, err = loop.LoadLangfuse(context.Background(), db.Settings())
	}
	if err != nil {
		log.Error("langfuse settings", "err", err)
		os.Exit(1)
	}
	if cleared != "" {
		// traces stop arriving, so the log says why: the file moved, a
		// binary in another checkout, or a mistyped --langfuse-env
		log.Warn("the hub's Langfuse file is gone; the Langfuse settings it set are cleared, and traces are off",
			"file", cleared, "langfuse_env", langfuseFile)
	}
	if langfuse.File != "" {
		// the addresses and the file, never a key
		log.Info("langfuse settings from the hub's Langfuse file", "file", langfuse.File,
			"relay_upstream", langfuse.RelayUpstream, "read_address", langfuse.ReadAddress)
	}
	if err := dockerRuntime.SetRelay(context.Background(), relaySettings(langfuse)); err != nil {
		log.Warn("the trace relay's settings were not handed to the egress proxy; the next wake retries", "err", err)
	}
	// Only for a hub with a docker loop: one without never touches a wall
	// that another hub on the daemon may be running (ADR-0028). Beside the
	// rest of the start, which it would hold up by a second or so a loop. A
	// docker loop that wakes meanwhile waits for it.
	loopRecords, err := db.Loops().List(context.Background())
	if err != nil {
		log.Error("loops", "err", err)
		os.Exit(1)
	}
	if slices.ContainsFunc(loopRecords, func(loopRecord *store.Loop) bool { return loopRecord.Runtime == store.RuntimeDocker }) {
		go dockerRuntime.IsolateNetworks(context.Background())
	}

	// The installation tokens the hub mints for github-app connections are
	// held nowhere but in the minter, so it is a redaction source of its
	// own, and teaches the redactor each token before handing it out
	// (#887).
	githubApps := &githubapp.Minter{API: *githubAPIFlag}
	// Redaction (#150): every secret Rulo holds, kept out of the
	// log, the stored transcripts and the API's responses. It reads the raw
	// db — it is the thing that knows the values — and everything else from
	// here down gets the decorated store instead, so no writer has to
	// remember the rule. Load once now: until the first load it redacts
	// nothing, and the wiring below starts writing immediately.
	// The operator token and the hub key are files rather than rows, and
	// a bare loop can read both (#643). The key is matched as its bytes and
	// as the hex the file holds, so the encodings of either are caught.
	hubKey := db.HubKey()
	redactor := redact.New(redact.Sources{
		redact.StoreSource{Store: db},
		githubApps,
		redact.Fixed{
			{Name: "operator_token", Value: operatorToken},
			{Name: "hub_key", Value: string(hubKey)},
			{Name: "hub_key", Value: hex.EncodeToString(hubKey)},
		},
	}, redactTTL)
	if err := redactor.Refresh(context.Background()); err != nil {
		log.Error("load secrets for redaction", "err", err)
		os.Exit(1)
	}
	githubApps.Minted = redactor.Refresh
	log = slog.New(redact.Handler(logTo, redactor))
	slog.SetDefault(log)
	rdb := redact.Store(db, redactor)
	// The cloud runtime reads its account from the store, so it joins the
	// others once there is one (ADR-0059).
	cloudRuntime := newCloudRuntime(rdb, hubKey, *dataDir, *claudeBin, cloudAPI)
	cloudRuntime.CLI.StartWithin = time.Duration(*cloudStartWithinSec) * time.Second
	// a dir another user holds fails every cloud start loudly, on the loop,
	// and needn't stop a hub that runs no cloud loop
	if removed, err := cloudRuntime.CLI.Prepare(); err != nil {
		log.Error("the cloud loops' run dir is unusable; no cloud loop can start", "err", err)
	} else if removed > 0 {
		log.Info("removed what a stopped hub left of its cloud starts", "removed", removed)
	}
	runtimes[store.RuntimeCloud] = cloudRuntime

	pubsub := bus.New()

	// wire the object graph; router and manager reference each other through
	// late-bound deps
	var router *route.Router
	var scheduler *sched.Scheduler

	// cloud loops are held until the first check of the public address
	// passes, which RunCloudChecks makes as the hub starts
	cloudGate := loop.NewCloudGate(func() (string, error) {
		return storedSetting(rdb.Settings(), store.SettingCloudAddress)
	}, func() (bool, error) {
		_, signedIn, err := store.SignedInAccount(context.Background(), rdb.ClaudeLogins(), store.DefaultClaudeLogin)
		return signedIn, err
	})
	deps := loop.Deps{
		Store:                     rdb,
		Bus:                       pubsub,
		Runtimes:                  runtimes,
		WorkstationHealthInterval: healthInterval,
		ProblemDownGrace:          time.Duration(*downGraceSec) * time.Second,
		ExitGrace:                 time.Duration(*exitGraceSec) * time.Second,
		BackgroundHold:            time.Duration(*backgroundHoldSec) * time.Second,
		PartialMessages:           *partials,
		Logger:                    log,
		DataDir:                   *dataDir,
		CloudGate:                 cloudGate,
		GitHubHelpers:             githubHelpers,
		EgressReach: func(ctx context.Context, loopRecord *store.Loop, host string) loop.EgressReach {
			return httpapi.EgressReach(ctx, rdb, dockerRuntime, loopRecord, host)
		},
		SecretsChanged: func(ctx context.Context) {
			if err := redactor.Refresh(ctx); err != nil {
				log.Error("reload secrets for redaction", "err", err)
			}
		},
		RenderPrompt: func(loopRecord *store.Loop) loop.Prompt {
			cat, rules := catalogOf(rdb, loopRecord), rulesOf(rdb)
			return loop.Prompt{
				System:         loop.SystemPrompt(loopRecord, cat, rules, build.Version),
				StandingChange: loop.StandingInstructionsPreamble(loopRecord, cat, rules, build.Version),
			}
		},
		MCPEndpoint: func(loopRecord *store.Loop) string {
			if loopRecord.Runtime == store.RuntimeCloud {
				// a cloud session reaches the hub over the internet, through
				// the public address in front of the cloud listener
				address, err := cloudAddress(context.Background(), rdb.Settings(), *cloudLoopbackAddress)
				if err != nil {
					log.Warn("cloud loop not woken", "loop", loopRecord.Name, "err", err)
				}
				if address == "" {
					return ""
				}
				// the gate held the wake until a check passed; this is the
				// address the session gets, so it must be the one that did
				if !cloudGate.PassedFor(address, time.Now().UnixMilli()) {
					log.Warn("cloud loop not woken: the public address has not just passed its check", "loop", loopRecord.Name)
					return ""
				}
				return address + "/mcp"
			}
			host, port, err := net.SplitHostPort(mcpAddr)
			if err != nil {
				return ""
			}
			switch {
			case loopRecord.Runtime == store.RuntimeDocker:
				// containers reach the host through the gateway alias the
				// proxy is created with; --mcp-listen must therefore name an
				// address the docker bridge can reach — and only it, the
				// API's --listen stays on loopback (#238)
				host = "host.docker.internal"
			case isWildcard(host):
				host = "127.0.0.1"
			}
			return "http://" + net.JoinHostPort(host, port) + "/mcp"
		},
		OnTurnStart: func(loopRecord *store.Loop, answering bool) {
			router.StartTurn(loopRecord.ID, answering)
		},
		SendsThisTurn: func(loopID string) []string {
			return router.TurnSends(loopID)
		},
		OnTurnDone: func(loopRecord *store.Loop, wake loop.NextWake) {
			scheduler.ScheduleAfterTurn(loopRecord, wake.After, wake.Asked, wake.At)
		},
		ClaudeToken: func(ctx context.Context, login string) (string, error) {
			return loop.ClaudeTokenFor(ctx, rdb, login)
		},
	}
	models := loop.NewModels(rdb, pubsub, runtimes[defaultRuntime], defaultRuntime, ver, log)
	modelLists := loop.NewModelLists(rdb, func(ctx context.Context, token string) ([]claude.APIModel, error) {
		return claude.ListModels(ctx, cloudAPI, token)
	}, log)
	models.UseLists(modelLists)
	deps.ObserveModel = models.Observe
	deps.PlanUsage = loop.NewPlanUsage(rdb.Settings(), rdb.ClaudeLogins())
	planCap := loop.NewPlanCap(rdb.Settings(), rdb.ClaudeLogins(), log)
	// read before the actors start, so a hub restarted while capped
	// starts its loops capped
	if err := planCap.Refresh(context.Background()); err != nil {
		log.Error("plan cap", "err", err)
		os.Exit(1)
	}
	deps.PlanCap = planCap
	releaseInterval := loop.DefaultReleaseInterval
	if *releaseIntervalSec > 0 {
		releaseInterval = time.Duration(*releaseIntervalSec) * time.Second
	}
	deps.Release = loop.NewRelease(releaseInterval)
	deps.CloudUsage = loop.NewCloudUsage(cloudPlanUsage(cloudRuntime), deps.PlanUsage, planCap, log)
	// each loop's figures, read back from the operator's Langfuse on a
	// slow cadence, never on a loop's turn (#1300)
	figuresEvery := 5 * time.Minute
	if *figuresRefreshSec > 0 {
		figuresEvery = time.Duration(*figuresRefreshSec) * time.Second
	}
	loopFigures := figures.NewReader(rdb.Settings(), rdb.Loops(), rdb.Turns(), figures.NewLangfuseSource(30*time.Second), figuresEvery, log)
	cloudSignIn, err := newClaudeSignIn(*claudeBin, filepath.Join(*dataDir, "cloud-sign-in"), dockerRuntime)
	if err != nil {
		log.Error("remove an unfinished cloud sign-in", "err", err)
		os.Exit(1)
	}
	// the account's token is refreshed by the CLI that signed it in
	// (ADR-0058)
	loginRefresh := loop.NewLoginRefresh(rdb.ClaudeLogins(), cloudSignIn.Refresh, func(ctx context.Context) {
		if err := redactor.Refresh(ctx); err != nil {
			log.Error("reload secrets for redaction", "err", err)
		}
	}, log)
	manager := loop.NewManager(deps)
	planCap.OnChange(manager.CapChanged)
	cloudGate.OnChange(manager.CloudGateChanged)
	cloudRuntime.HandOff = manager.CloudHandOff
	router = route.New(rdb, pubsub, manager, log)
	files, err := attach.Open(filepath.Join(*dataDir, "files"))
	if err != nil {
		log.Error("files directory", "err", err)
		os.Exit(1)
	}
	router.SetFiles(files, redactor.Text)
	router.SetWorkstations(manager)
	scheduler = sched.New(rdb, pubsub, manager, log)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := manager.Boot(ctx); err != nil {
		log.Error("boot recovery", "err", err)
		os.Exit(1)
	}
	// close sessions left dangling by a previous crash (best effort)
	_ = rdb.Sessions().EndDangling(ctx, store.EndReasonCrash, time.Now().UnixMilli())

	scheduler.Recover(ctx) // before anything is served, which may ask for a tick
	go scheduler.Run(ctx)
	go manager.WatchSends(ctx)
	go planCap.Run(ctx)
	go loopFigures.Run(ctx)
	go loginRefresh.Run(ctx)
	models.Start(ctx)
	go modelLists.Run(ctx)
	go pruneEvents(ctx, rdb, *retentionDays, log)
	go sweepUsers(ctx, hubUsers, log)
	go expireAttachments(ctx, router, log)

	// Every pending send is the last process's: nothing in this one can
	// send yet, because the MCP and API listeners are bound only after the
	// surfaces start. Sweeping after them would fail a send this process
	// is about to make.
	hubLedger := &outbound.Ledger{Store: rdb, Bus: pubsub, Log: log, Surface: "hub"}
	hubLedger.FailInterruptedSends(ctx, "at startup")
	bridge := telegram.NewBridge(rdb, pubsub, router, log, *telegramAPI)
	bridge.SetBindSettle(time.Duration(*bindSettleSec) * time.Second)
	bridge.SetAnswerTimeout(time.Duration(*answerTimeoutSec) * time.Second)
	bridge.Start(ctx)
	slackSurface := slack.New(rdb, pubsub, router, log, *slackAPI)
	slackSurface.Start(ctx)
	// After the surfaces start, so their mirrors have subscribed and see
	// every close; an adapter also stops a platform poll that is voted in
	// after its close (ADR-0041).
	go closePolls(ctx, router, log)

	loginChecker := loop.NewLoginChecker(rdb, runtimes[defaultRuntime], log)
	// a login other than the default serves contained loops (ADR-0060)
	loginChecker.Contained = dockerRuntime

	// Settings → Cloud can open the cloud listener too (ADR-0056);
	// one --cloud-listen opened is only reported there.
	cloudSwitch := &cloudListenerSwitch{settings: rdb.Settings(), log: log}
	if cloudListener != nil {
		cloudSwitch.flagOpened(cloudAddr)
	}
	api := &httpapi.Server{
		Store:        rdb,
		Bus:          pubsub,
		Manager:      manager,
		Router:       router,
		Sched:        scheduler,
		Models:       models,
		ModelLists:   modelLists,
		LoginChecker: loginChecker,
		PlanCap:      planCap,
		PlanUsage:    deps.PlanUsage,
		Figures:      loopFigures,
		Users:        hubUsers,
		Surfaces: map[string]surface.Surface{
			store.SurfaceTelegram: bridge,
			store.SurfaceSlack:    slackSurface,
		},
		DataDir:        *dataDir,
		ClaudeVer:      ver,
		Build:          build,
		DefaultRuntime: defaultRuntime,
		BareAllowed:    *allowBare || *runtimeChoice == store.RuntimeBare,
		RuntimeAvailable: func(ctx context.Context, kind string) error {
			if kind == store.RuntimeDocker {
				return dockerRuntime.Available(ctx)
			}
			return nil
		},
		GVisorReady:           dockerRuntime.GVisorReady,
		LoopListenerReachable: listenerReachable,
		SecretsChanged: func(ctx context.Context) {
			if err := redactor.Refresh(ctx); err != nil {
				log.Error("reload secrets for redaction", "err", err)
			}
		},
		RedactStored: func(ctx context.Context, since int64, until time.Time, also map[string]string) {
			values := make([]redact.Secret, 0, len(also))
			for name, value := range also {
				values = append(values, redact.Secret{Name: name, Value: value})
			}
			redactor.Hold(values, until)
			if _, err := rdb.Events().Rewrite(ctx, since, redactor.Text); err != nil {
				log.Error("mask a credential in stored events", "err", err)
			}
		},
		OperatorToken: operatorToken,
		ListenAddr:    apiAddr,
		TrustedHosts:  splitList(*trustedHosts),
		PublicURL:     publicURL,
		Egress:        dockerRuntime,
		TraceRelay: func(ctx context.Context, langfuse store.Langfuse) error {
			return dockerRuntime.SetRelay(ctx, relaySettings(langfuse))
		},
		CloudListener:        cloudSwitch,
		PromptsChat:          promptschat.HTTPFetcher{Base: *promptsChatFlag},
		CloudLoopbackAddress: *cloudLoopbackAddress,
		CloudGate:            cloudGate,
		CloudSignIn:          cloudSignIn,
		LoginLocks:           loginRefresh,
		ClaudeAPIBase:        cloudAPI,
		GitHubApps:           githubApps,
		CloudAccounts:        cloudAccounts{runtime: cloudRuntime, image: dockerRuntime},
		CloudSessions:        cloudSessions{runtime: cloudRuntime},
		CloudEnvironments:    cloudEnvironments{runtime: cloudRuntime},
		CloudHooks:           cloudRuntime,
		EgressFlag:           egressFlag(allowEntries),
		Log:                  log,
		WebFS:                web.Dist(),
	}

	if publicURL != "" && !api.AnswersTo(publicURL) {
		log.Warn("the control room refuses requests that name --public-url's host, so links to it may not open; name the host with --trusted-host too",
			"public_url", publicURL)
	}

	srv := httpapi.OperatorHTTPServer(redact.HTTP(api.Handler(), redactor))
	// the Claude proxy streams the model's answer to the loop as it comes,
	// outside the redactor: the hub redacts it from the loop's own stream
	// (ADR-0058), and the GitHub token route serves the token
	// the redactor would blank (#887)
	loopMux := http.NewServeMux()
	loopMux.Handle(loop.ClaudeProxyPath+"/", api.ClaudeProxyHandler())
	loopMux.Handle(loop.GitHubTokenPath, api.GitHubTokenHandler())
	loopMux.Handle("/", redact.HTTP(api.MCPHandler(), redactor))
	mcpSrv := httpapi.LoopHTTPServer(loopMux)

	listeners := []served{
		{name: "api", srv: srv, listener: apiListener, addr: apiAddr},
		// Failing the loop-facing listener takes the whole hub down: a
		// workstation with no hub to reach cannot take a turn, and a fleet
		// that looks healthy and never wakes is the worse failure.
		{name: "mcp", srv: mcpSrv, listener: mcpListener, addr: mcpAddr},
	}
	// a session that never reached the hub is the address check's verdict
	cloudRuntime.Unreached = api.CloudSessionUnreached
	// a start in another environment holds the loop at its setup check
	cloudRuntime.Misplaced = api.CloudSessionMisplaced
	// the cloud listener redacts every response but the connections a
	// session is handed as it starts, which it writes past the redactor
	// (ADR-0059)
	cloudHandler := api.CloudHandler(func(next http.Handler) http.Handler { return redact.HTTP(next, redactor) })
	cloudSwitch.handler = cloudHandler
	if cloudListener != nil {
		listeners = append(listeners, served{name: "cloud", listener: cloudListener, addr: cloudAddr,
			srv: httpapi.CloudHTTPServer(cloudHandler)})
	}
	cloudSwitch.reopen(ctx)
	if cloudAddr == "" {
		cloudAddr, _ = cloudSwitch.Listening()
	}
	go api.RunCloudChecks(ctx, httpapi.CloudCheckEvery)
	// the account is checked once as the hub starts, so the page has a state
	// before anyone asks
	go api.CheckCloudAccount(ctx)
	// The bound addresses, not the flags: with a port of 0 this line is the
	// only place the ports are said, and the itest harness reads them here.
	log.Info("rulo listening", "addr", apiAddr, "mcp_addr", mcpAddr, "cloud_addr", cloudAddr, "data", *dataDir, "ui", api.WebFS != nil)
	serveErr := serve(ctx, log, listeners...)
	stop() // a listener that failed takes the rest of the hub down with it
	cloudSwitch.stop()
	if serveErr != nil {
		log.Error("serve", "err", serveErr)
	}
	// After serve, which has drained the handlers: a stopped actor answers a
	// pause or a kill as done (#1113), true only if no handler can still ask
	// one whose cloud session holds a live token.
	manager.Shutdown()
	if stopSurfaces(log, bridge, slackSurface) {
		// Every surface has settled what it held. A send still pending was
		// on its way to one when it stopped, and nothing is left to send
		// it: it fails now, with the store still open, rather than at the
		// next start (ADR-0036).
		hubLedger.FailInterruptedSends(context.Background(), "at shutdown")
	}
	if serveErr != nil {
		// A hub that stopped serving is a failed hub, whatever it did
		// before: a supervisor reads the exit status, not the log (#253).
		// os.Exit skips the deferred close.
		_ = db.Close()
		os.Exit(1)
	}
}

// surfaceStopTimeout bounds how long a stopping hub waits for its surfaces
// to settle their sends. A send still mid-request when it runs out is left
// pending, and the next start fails it.
const surfaceStopTimeout = 10 * time.Second

// stopSurfaces stops every surface, all at once, and reports whether each
// settled its sends before the timeout ran out. One that did not may still
// be sending, so nothing it held can be called unsent yet.
func stopSurfaces(log *slog.Logger, surfaces ...surface.Surface) bool {
	ctx, cancel := context.WithTimeout(context.Background(), surfaceStopTimeout)
	defer cancel()
	var stopping sync.WaitGroup
	for _, one := range surfaces {
		stopping.Go(func() { one.Stop(ctx) })
	}
	stopping.Wait()
	if ctx.Err() != nil {
		log.Warn("surfaces did not stop in time; their unsettled sends fail at the next start", "timeout", surfaceStopTimeout)
		return false
	}
	return true
}

// served is one of the hub's listeners and the server on it.
type served struct {
	name     string
	srv      *http.Server
	listener net.Listener
	addr     string
}

// serve serves every listener until ctx ends or one of them fails, then
// shuts them all down. It returns the failure, naming the listener and its
// address, or nil for a shutdown the operator asked for.
func serve(ctx context.Context, log *slog.Logger, listeners ...served) error {
	failed := make(chan error, len(listeners))
	for _, one := range listeners {
		go func() {
			// Serve returns only on a failure, until Shutdown makes it
			// return ErrServerClosed
			if err := one.srv.Serve(one.listener); !errors.Is(err, http.ErrServerClosed) {
				failed <- fmt.Errorf("%s listener on %s: %w", one.name, one.addr, err)
			}
		}()
	}
	var serveErr error
	select {
	case <-ctx.Done():
		log.Info("shutting down")
	case serveErr = <-failed:
	}
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, one := range listeners {
		_ = one.srv.Shutdown(shutCtx)
	}
	return serveErr
}

// printToken serves `rulo token`, which reads the credential rather than
// minting one where a fleet already runs: an operator who lost the value
// needs it back, and a data directory with no token yet has had no first run
// to print it.
func printToken(args []string) {
	fs := flag.NewFlagSet(runName()+" token", flag.ExitOnError)
	dataDir := fs.String("data-dir", defaultDataDir(), "directory holding the fleet whose token to print")
	_ = fs.Parse(args)
	// `rulo token ~/.rulo` reads as the obvious thing to type and means
	// nothing: the path is a flag's argument. Printing the *default* fleet's
	// credential in answer to a command naming another one is the same
	// mistake as #247, with the value on stdout by design.
	if fs.NArg() > 0 {
		usageError("unknown argument %q — the directory goes to --data-dir", fs.Arg(0))
	}

	token, minted, err := operator.Load(*dataDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if minted {
		fmt.Fprintf(os.Stderr, "no fleet has run in %s yet; minted a token for it\n", *dataDir)
	}
	fmt.Println(token)
}

// bindLoopListener binds the loop listener where --mcp-listen says, and,
// when it is unset, on loopback for a hub of bare loops (a nil
// bridgeGateway), or where a docker workstation can reach it (#475): the
// docker bridge's gateway, an address the workstations come in at and the
// network around this machine is not routed to by default (a same-link host
// reaches it only by routing the bridge subnet here), when it is one of this
// machine's addresses. An engine in a VM, Docker Desktop's, has no such address here
// and forwards workstations to this machine's loopback, which is where the
// listener goes then, and whenever docker does not answer or the gateway
// will not bind. Every bare loop reaches either. It returns the listener and
// the address it was bound for, spelled as asked.
func bindLoopListener(ctx context.Context, log *slog.Logger, apiAddr, flagAddr, port string, bridgeGateway func(context.Context) (string, error)) (net.Listener, string, error) {
	if flagAddr != "" {
		listener, err := listenLoop(apiAddr, flagAddr)
		return listener, flagAddr, err
	}
	loopback := net.JoinHostPort("127.0.0.1", port)
	if bridgeGateway == nil {
		listener, err := listenLoop(apiAddr, loopback)
		return listener, loopback, err
	}
	gateway, err := bridgeGateway(ctx)
	switch {
	case err != nil:
		log.Info("loop listener on loopback: docker reports no bridge to bind", "err", err)
	case !isLocalAddress(gateway):
		log.Info("loop listener on loopback: the docker bridge is not on this machine, so its engine forwards workstations to loopback", "bridge_gateway", gateway)
	default:
		addr := net.JoinHostPort(gateway, port)
		listener, err := listenLoop(apiAddr, addr)
		if err == nil {
			log.Info("loop listener on the docker bridge: workstations reach it, other hosts only by routing the bridge subnet through this machine", "mcp_listen", addr)
			return listener, addr, nil
		}
		log.Warn("loop listener on loopback: the docker bridge would not bind, so docker workstations cannot reach the hub", "mcp_listen", addr, "err", err)
	}
	listener, err := listenLoop(apiAddr, loopback)
	return listener, loopback, err
}

// listenLoop binds the loop listener on addr. The two listeners are the
// boundary this fleet rests on: workstations are allowlisted to the MCP port
// alone, so the API's address must not be it (#238). One address serving
// both would hand every workstation the operator's API back.
func listenLoop(apiAddr, addr string) (net.Listener, error) {
	if _, _, err := splitMCPListen(apiAddr, addr); err != nil {
		return nil, err
	}
	return net.Listen("tcp", addr)
}

// flagPassed reports whether a flag was set on the command line, as opposed
// to left at its default.
func flagPassed(name string) bool {
	passed := false
	flag.Visit(func(f *flag.Flag) { passed = passed || f.Name == name })
	return passed
}

// splitMCPListen takes --mcp-listen apart into the host the loop-facing
// endpoint binds and the port workstations are allowlisted to reach. It
// refuses an address that would put that endpoint back on the operator's own
// listener: the separation is what makes the API unreachable from inside a
// workstation, so a collision is a misconfiguration to stop on with a reason,
// not to leave to whichever bind loses the race (#238).
func splitMCPListen(apiAddr, mcpAddr string) (host, port string, err error) {
	apiHost, apiPort, err := net.SplitHostPort(apiAddr)
	if err != nil {
		return "", "", fmt.Errorf("--listen %q: %w", apiAddr, err)
	}
	mcpHost, mcpPort, err := net.SplitHostPort(mcpAddr)
	if err != nil {
		return "", "", fmt.Errorf("%q: %w", mcpAddr, err)
	}
	if mcpPort == "" {
		return "", "", fmt.Errorf("%q names no port", mcpAddr)
	}
	// Port 0 is the kernel's pick, which is never a port already bound.
	if mcpPort == apiPort && mcpPort != "0" && sameInterface(apiHost, mcpHost) {
		return "", "", fmt.Errorf("%q would serve /mcp on the API's own port; workstations reach this port, and the API must not be on it", mcpAddr)
	}
	return mcpHost, mcpPort, nil
}

// boundAddr is the address a listener holds, spelled with the host its flag
// named: the port is the one actually bound, which differs from the flag's
// when that asked for 0, and the host stays as the operator wrote it, since
// the API's Host check compares requests against that spelling.
func boundAddr(flagAddr string, listener net.Listener) string {
	host, _, _ := net.SplitHostPort(flagAddr)
	return net.JoinHostPort(host, strconv.Itoa(listener.Addr().(*net.TCPAddr).Port))
}

// cloudListenAddr is the address --cloud-listen binds. A port alone, written
// `8090` or `:8090`, is a port on loopback: the listener is meant to face the
// internet only through the tunnel or TLS proxy the operator puts in front of
// it (ADR-0056), so binding wider takes naming the host.
func cloudListenAddr(flagValue string) (string, error) {
	if !strings.Contains(flagValue, ":") {
		flagValue = ":" + flagValue
	}
	host, port, err := net.SplitHostPort(flagValue)
	if err != nil {
		return "", err
	}
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return "", fmt.Errorf("port %q is not a port number", port)
	}
	// Go binds an empty host on every interface; here it is the port alone.
	if host == "" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port), nil
}

// sameInterface reports whether two host halves on one port could be the same
// socket. Spelling is not the test: "localhost" and "127.0.0.1" are one
// address, and a wildcard is every address. Names are resolved because an
// operator writing the two listeners differently is exactly the case where a
// silent collision would cost the most; a name that does not resolve falls
// back to its spelling, which is all there is to go on.
func sameInterface(hostA, hostB string) bool {
	if isWildcard(hostA) || isWildcard(hostB) || hostA == hostB {
		return true
	}
	aIPs, errA := net.LookupIP(hostA)
	bIPs, errB := net.LookupIP(hostB)
	if errA != nil || errB != nil {
		return false
	}
	for _, ipA := range aIPs {
		for _, ipB := range bIPs {
			if ipA.Equal(ipB) {
				return true
			}
		}
	}
	return false
}

// isWildcard reports whether an address's host half binds every interface,
// which makes it both a collision with any other host on the same port and a
// thing a client has to be given a real address for.
func isWildcard(host string) bool {
	return host == "" || host == "0.0.0.0" || host == "::"
}

// loopListenerReachable refuses a loop listener a docker workstation cannot
// reach (#474). On an engine that runs on this machine, a workstation comes
// in at the bridge gateway, an address of this machine, so the listener
// must be bound to that address or to every address: loopback, or any other
// one address, refuses the connection. An engine in a VM, Docker Desktop's,
// has no such gateway here and forwards host.docker.internal to this
// machine itself, so nothing is refused there, nor when the engine cannot
// say where its bridge is: a guess that refuses a working setup is worse
// than the miss.
func loopListenerReachable(ctx context.Context, dockerRuntime *docker.Runtime, bound net.IP, mcpPort string) error {
	if bound.IsUnspecified() {
		return nil
	}
	gateway, err := dockerRuntime.BridgeGateway(ctx)
	if err != nil || !isLocalAddress(gateway) || bound.Equal(net.ParseIP(gateway)) {
		return nil
	}
	return fmt.Errorf("docker workstations reach the loop listener over the docker bridge at %s, and --mcp-listen is bound to %s; start %s with --mcp-listen %s",
		gateway, bound, runName(), net.JoinHostPort(gateway, mcpPort))
}

// isLocalAddress reports whether an IP is one of this machine's interface
// addresses.
func isLocalAddress(addr string) bool {
	ip := net.ParseIP(addr)
	addrs, err := net.InterfaceAddrs()
	if ip == nil || err != nil {
		return false
	}
	for _, ifaceAddr := range addrs {
		if ipNet, ok := ifaceAddr.(*net.IPNet); ok && ipNet.IP.Equal(ip) {
			return true
		}
	}
	return false
}

// expireAttachments removes kept files past their 30 days, hourly (#123).
// Unlike events it is not the operator's to tune: 30 days is the retention
// the operator decided on for files, and the rows outlive it anyway.
func expireAttachments(ctx context.Context, router *route.Router, log *slog.Logger) {
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	for {
		if expired, err := router.ExpireAttachments(ctx); err != nil {
			log.Warn("attachments expiry", "err", err)
		} else if expired > 0 {
			log.Info("attachments expired", "files", expired)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// closePolls closes each poll when its close time comes (ADR-0041). The
// first pass runs at startup, for the polls whose time passed while the hub
// was down.
func closePolls(ctx context.Context, router *route.Router, log *slog.Logger) {
	tick := time.NewTicker(route.PollCloseInterval)
	defer tick.Stop()
	for {
		if closed, err := router.CloseDuePolls(ctx); err != nil {
			log.Warn("polls close", "err", err)
		} else if closed > 0 {
			log.Info("polls closed", "polls", closed)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// pruneEvents enforces the events-retention baseline (docs/QUALITY.md):
// hourly, delete raw events older than the retention window.
func pruneEvents(ctx context.Context, db store.Store, days int, log *slog.Logger) {
	if days <= 0 {
		return
	}
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	for {
		cutoff := time.Now().AddDate(0, 0, -days).UnixMilli()
		if pruned, err := db.Events().DeleteBefore(ctx, cutoff); err != nil {
			log.Warn("events prune", "err", err)
		} else if pruned > 0 {
			log.Info("events pruned", "rows", pruned, "older_than_days", days)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// sweepUsers forgets, hourly, the sign-in rows nothing else removes:
// sessions past their limits whose cookie never came back, and stale
// throttle counts (ADR-0048).
func sweepUsers(ctx context.Context, hubUsers *users.Users, log *slog.Logger) {
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	for {
		if err := hubUsers.Sweep(ctx); err != nil {
			log.Warn("users sweep", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// catalogOf resolves who a loop can address, fresh for each prompt build:
// its conversations and the channels among them, its peers in those
// channels, its team, the people allowed to talk to the fleet, and its own
// owner with whether a private chat to them exists yet (#45, #288).
func catalogOf(db store.Store, self *store.Loop) loop.Catalog {
	ctx := context.Background()
	// The caller's copy is the actor's, taken when it last loaded the loop;
	// ownership changes through the API, so read it back before describing
	// who this loop can reach.
	if fresh, err := db.Loops().Get(ctx, self.ID); err == nil {
		self = fresh
	}
	loops, loopsErr := db.Loops().List(ctx)
	// a hub whose channels cannot be read teaches no channel, and one whose
	// rooms cannot be read teaches its channels as hub-only; either is
	// logged, since the loop is told it reaches less than it does until
	// its next prompt build reads them
	channels, err := db.Channels().List(ctx)
	if err != nil {
		slog.Warn("catalog: channels unreadable, teaching none", "loop", self.Name, "err", err)
	}
	rooms, err := db.Rooms().List(ctx, self.ID)
	if err != nil {
		slog.Warn("catalog: rooms unreadable, teaching channels hub-only", "loop", self.Name, "err", err)
	}
	cat := loop.Catalog{Conversations: loop.ConversationsOf(self, channels, loops, rooms), OwnerDMReady: self.OwnerDMReady()}
	cat.BotUsername, _ = botOf(self)
	// an owner user the loop can't reach is named with why, never read as
	// no owner at all (ADR-0075)
	if self.OwnerUserID != "" {
		if user, err := db.Users().Get(ctx, self.OwnerUserID); err == nil {
			cat.OwnerUser = user.Name
			if self.OwnerReach != "" {
				cat.OwnerUnreachable = loop.OwnerUnreachable(self)
			}
		}
	}
	// a team that cannot be read goes unnamed, as its channels still list
	if self.Team != "" {
		if team, err := db.Teams().Get(ctx, self.Team); err == nil {
			cat.Team = &loop.Team{Name: team.Name, Description: team.Description}
		}
	}
	if loopsErr != nil {
		return cat
	}
	// a loop that shares no channel with this one is reached by none of its
	// mentions, so naming it would teach a mention that goes nowhere
	shared := map[string]bool{}
	for _, channel := range channels {
		if slices.Contains(channel.LoopIDs, self.ID) {
			for _, id := range channel.LoopIDs {
				shared[id] = true
			}
		}
	}
	// a paused loop is listed, marked: a pause holds it back and takes it
	// out of no channel, so a mention still reaches it (#1648)
	for _, loopRecord := range loops {
		if loopRecord.ID != self.ID && loopRecord.Status != store.StatusArchived && shared[loopRecord.ID] {
			bot, onSurface := botOf(loopRecord)
			cat.Peers = append(cat.Peers, loop.Peer{
				Name: loopRecord.Name, Mission: loopRecord.Mission, BotUsername: bot, Surface: onSurface,
				Paused: loopRecord.Status == store.StatusPaused,
			})
		}
	}
	// oldest first, so the catalog reads in the order people joined and
	// does not reshuffle between wakes
	// the allowed people by their stable key, to name the ones who have
	// messaged this loop privately
	allowed := map[string]loop.Person{}
	if senders, err := db.TGSenders().List(ctx); err == nil {
		for i := len(senders) - 1; i >= 0; i-- {
			sender := senders[i]
			if sender.Status != store.SenderAllowed {
				continue
			}
			person := loop.Person{Username: sender.Username, Display: sender.Display, TGUserID: sender.TGUserID}
			cat.People = append(cat.People, person)
			allowed[store.TGPerson(sender.TGUserID)] = person
			// every loop carries the hub's default Telegram owner, so a
			// Slack loop's owner is only ever read from its Slack senders
			if sender.TGUserID == self.OwnerTGUserID && self.Surface() != store.SurfaceSlack {
				owner := person
				cat.Owner = &owner
			}
		}
	}
	if senders, err := db.SlackSenders().List(ctx); err == nil {
		for i := len(senders) - 1; i >= 0; i-- {
			sender := senders[i]
			if sender.Status != store.SenderAllowed {
				continue
			}
			person := loop.Person{Username: sender.Username, Display: sender.Display, SlackUserID: sender.SlackUserID}
			cat.People = append(cat.People, person)
			allowed[store.SlackPerson(sender.SlackUserID)] = person
			if sender.SlackUserID == self.OwnerSlackUserID && self.Surface() == store.SurfaceSlack {
				owner := person
				cat.Owner = &owner
			}
		}
	}
	// the people other than the owner who have messaged this loop privately
	// on the surface it is on now: the ones it can write to first (ADR-0049)
	if chats, err := db.PrivateChats().List(ctx, self.ID); err == nil {
		owner := store.SlackPerson(self.OwnerSlackUserID)
		if self.Surface() == store.SurfaceTelegram {
			owner = store.TGPerson(self.OwnerTGUserID)
		}
		for _, chat := range chats {
			person, ok := allowed[chat.Person]
			if ok && store.PersonSurface(chat.Person) == self.Surface() && chat.Person != owner {
				cat.Private = append(cat.Private, person)
			}
		}
	}
	return cat
}

// botOf names the bot a loop posts as and the surface it posts on, or two
// empty strings for a loop with none.
func botOf(loopRecord *store.Loop) (bot, onSurface string) {
	switch loopRecord.Surface() {
	case store.SurfaceTelegram:
		return loopRecord.TGBotUsername, store.SurfaceTelegram
	case store.SurfaceSlack:
		return loopRecord.SlackBotName, store.SurfaceSlack
	}
	return "", ""
}

// rulesOf reads the fleet rules fresh for each prompt build, so an edit in
// the control room reaches every loop on its next wake (ADR-0024).
func rulesOf(db store.Store) []*store.FleetRule {
	rules, err := db.FleetRules().List(context.Background())
	if err != nil {
		return nil
	}
	return rules
}

// selectDefaultRuntime resolves --runtime per ADR-0017: docker is the
// default whenever the daemon is reachable, bare the opt-in uncontained
// alternative. Preflight failure is fatal only for the chosen default — the
// other runtime stays wired, and a loop on a broken one surfaces
// workstation_down at wake instead of blocking boot.
//
// `auto` means docker or nothing. It used to mean docker-if-you-have-it and
// otherwise host subprocesses, which is the one outcome a person who wrote
// `auto` cannot have asked for: claude with permissions bypassed on their own
// machine, announced by a log line among a hundred others (#240). Running
// uncontained is a legitimate choice and stays available — it is just not
// something Rulo decides on the operator's behalf because a daemon happened
// to be down.
func selectDefaultRuntime(log *slog.Logger, choice string, runtimes map[string]runtime.Runtime) (kind, claudeVersion string) {
	ctx := context.Background()
	if choice == "auto" {
		version, err := runtimes[store.RuntimeDocker].Preflight(ctx)
		if err == nil {
			return store.RuntimeDocker, version
		}
		log.Error("--runtime auto needs a reachable docker daemon: install or start docker, "+
			"or ask for host subprocesses deliberately with --runtime bare, which runs loops "+
			"uncontained under your own account (ADR-0017)", "err", err)
		os.Exit(1)
	}
	selected, ok := runtimes[choice]
	if !ok {
		log.Error("--runtime must be auto, docker, or bare", "got", choice)
		os.Exit(1)
	}
	version, err := selected.Preflight(ctx)
	if err != nil {
		log.Error("runtime preflight failed", "runtime", choice, "err", err)
		os.Exit(1)
	}
	return choice, version
}

// logEgressPosture says out loud, once at boot, whether the wall around
// workstation egress is up (ADR-0028). Both warnings describe a fleet that
// runs — with open egress, or with contained loops that cannot wake until the
// image exists — so neither is fatal. A wall on an engine without the
// CVE-2024-29018 fix is up for HTTP and open for DNS, and says so too (#899),
// as does one on an engine that can't keep the host off a loop network
// (#2093).
func logEgressPosture(log *slog.Logger, rt *docker.Runtime) {
	ctx := context.Background()
	image, ready := rt.EgressWall(ctx)
	switch {
	case image == "":
		log.Warn("workstation egress is open: no egress proxy configured, so a loop can reach any host (ADR-0028)")
		return
	case !ready:
		log.Warn("egress proxy image missing — contained loops cannot wake until it exists; run `make image`", "image", image)
	default:
		log.Info("workstation egress allowlisted", "proxy_image", image)
	}
	rt.WarnIfHostReachable(ctx)
	if version, err := rt.EngineVersion(ctx); err == nil && docker.ForwardsOutsideNames(version) {
		log.Warn("this docker engine lets a workstation resolve outside names, which can carry data past the egress allowlist (CVE-2024-29018): "+
			"use 26.0.0 or later, or 25.0.5 on 25.x, or 23.0.11 on 23.x", "engine", version)
	}
}

// egressFlag is --egress-allow for the settings view: nil when the hub was
// started without it, so the view shows no flag rather than an empty one.
func egressFlag(entries []string) []string {
	if !flagPassed("egress-allow") {
		return nil
	}
	if entries == nil {
		return []string{}
	}
	return entries
}

// splitList reads a comma-separated flag, dropping empties so a trailing
// comma is not an entry.
func splitList(value string) []string {
	var items []string
	for _, item := range strings.Split(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}
	return items
}

// healthCacheTTL sizes the docker runtime's batched-sweep cache to the poll
// cadence: half the interval, clamped to [1s, 10s].
func healthCacheTTL(interval time.Duration) time.Duration {
	ttl := interval / 2
	if ttl < time.Second {
		ttl = time.Second
	}
	if ttl > 10*time.Second {
		ttl = 10 * time.Second
	}
	return ttl
}

// usageError refuses an invocation Rulo cannot honour, on stderr and with
// exit 2: the conventional code for "your command line is wrong", said
// before anything starts. It names the subcommands there are and where
// the flag list lives, because someone who typed a subcommand is exactly who
// does not know either.
func usageError(format string, args ...any) {
	name := runName()
	fmt.Fprintf(os.Stderr, "%s: %s\n\n", name, fmt.Sprintf(format, args...))
	fmt.Fprintf(os.Stderr, "usage: %[1]s [flags]\n"+
		"  or:  %[1]s token [--data-dir dir]\n"+
		"  or:  %[1]s images\n"+
		"  or:  %[1]s user add|reset|list|remove [name] [--role role] [--data-dir dir]\n"+
		"  or:  sudo %[1]s upgrade [vX.Y.Z | main] [--dry-run] [--from-source checkout]\n\n"+
		"`%[1]s --help` lists the flags.\n", name)
	os.Exit(2)
}

// openDB opens the hub's database, forgetting its sealed secrets when
// asked to and its key is missing or wrong.
func openDB(path string, forgetSecrets bool) (*sqlite.DB, bool, error) {
	if forgetSecrets {
		return sqlite.OpenForgettingSecrets(path)
	}
	db, err := sqlite.Open(path)
	return db, false, err
}

// defaultDataDir is the data directory a command uses when none is named.
func defaultDataDir() string {
	dir, _ := datadir.Default()
	return dir
}

func containsVersion(full, version string) bool {
	return len(full) >= len(version) && full[:len(version)] == version
}

// companionBin resolves a helper bare loops run beside the hub: the flag's
// path, or the helper next to this binary under either name (besideBin),
// where make builds it and the release archive puts it. It returns "" when
// there is no such file, so a hub built without it starts, and says so.
func companionBin(flagPath, helper string) string {
	path := flagPath
	if path == "" {
		self, err := os.Executable()
		if err != nil {
			return ""
		}
		path = besideBin(self, helper)
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return ""
	}
	if info, err := os.Stat(path); err != nil || info.IsDir() {
		return ""
	}
	return path
}

// langfuseEnvPath is the Langfuse file the hub reads at
// start: the flag's path, or docker/langfuse/hub.env in the checkout
// whose bin/ holds this binary, where scripts/langfuse-setup.sh writes it
// (#1388). Not the working directory: a unit's is the hub user's home.
func langfuseEnvPath(flagPath string) string {
	path := flagPath
	if path == "" {
		self, err := os.Executable()
		if err != nil {
			return ""
		}
		path = filepath.Join(filepath.Dir(filepath.Dir(self)), "docker", "langfuse", "hub.env")
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	return path
}

// githubLinkDir makes the directory a bare loop holding a github-app has
// ahead on PATH: one gh, a link to spool-github, which hands the real gh
// its token (#1054). It is made afresh at every start, so it always points
// at the helper this hub found.
func githubLinkDir(dataDir, helper string) (string, error) {
	dir := filepath.Join(dataDir, "github-bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	link := filepath.Join(dir, "gh")
	if err := os.Remove(link); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return dir, os.Symlink(helper, link)
}

// relaySettings is the trace relay's part of the Langfuse settings: the
// upstream, the read address, and the ingest key as the header it sends.
func relaySettings(langfuse store.Langfuse) docker.RelaySettings {
	return docker.RelaySettings{
		Upstream:      langfuse.RelayUpstream,
		ReadAddress:   langfuse.ReadAddress,
		Authorization: loop.LangfuseAuthorization(langfuse.IngestKey),
	}
}

// logUnclaimedOwners says at each start how many loops hold an unclaimed
// owner, an account linked to no user, until none does: each claim ends at
// 1.1, leaving its loop with no owner (ADR-0075).
func logUnclaimedOwners(ctx context.Context, db *sqlite.DB, log *slog.Logger) {
	loops, err := db.Loops().List(ctx)
	if err != nil {
		log.Error("unclaimed owners", "err", err)
		return
	}
	unclaimed := 0
	for _, loopRecord := range loops {
		if loopRecord.Status != store.StatusArchived && loopRecord.OwnerUnclaimed() {
			unclaimed++
		}
	}
	if unclaimed > 0 {
		log.Warn("loops are owned by a chat account that belongs to no user; the claim ends at 1.1, leaving each with no owner: "+
			"the account's person links it in Settings → Account, or an admin names an owner",
			"loops", unclaimed)
	}
}
