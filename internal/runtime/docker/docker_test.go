package docker

import (
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/enes-alatas/spool/internal/runtime"
)

func TestExecArgvCarriesNoEnvValues(t *testing.T) {
	spec := runtime.Spec{
		LoopID:    "abc",
		WorkDir:   runtime.WorkstationHome,
		SessionID: "sess-1",
		Env: map[string]string{
			"CLAUDE_CODE_OAUTH_TOKEN": "sk-secret",
			"API_KEY":                 "hunter2",
		},
	}
	argv, err := execArgv(spec, containerName(spec.LoopID), nil, "")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(argv, " ")
	if strings.Contains(joined, "sk-secret") || strings.Contains(joined, "hunter2") {
		t.Fatalf("secret value leaked into argv: %q", joined)
	}
	wantPrefix := []string{
		"exec", "--interactive", "--workdir", runtime.WorkstationHome,
		"--env", "API_KEY", "--env", "CLAUDE_CODE_OAUTH_TOKEN", // sorted, value-less
		"rulo-ws-abc", "claude",
	}
	if !reflect.DeepEqual(argv[:len(wantPrefix)], wantPrefix) {
		t.Fatalf("argv prefix = %q, want %q", argv[:len(wantPrefix)], wantPrefix)
	}
	if !strings.Contains(joined, "--session-id sess-1") {
		t.Fatalf("claude args missing from argv: %q", joined)
	}
	if strings.Contains(joined, "--tty") || contains(argv, "-t") {
		t.Fatalf("a TTY would break the stream protocol (ADR-0018): %q", joined)
	}
}

// A workstation loop set to work alone runs claude with the Agent tool
// denied, as a bare one does (#855).
func TestExecArgvDeniesSubagents(t *testing.T) {
	argv, err := execArgv(runtime.Spec{LoopID: "abc", SessionID: "sess-1", NoSubagents: true}, "rulo-ws-abc", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if joined := strings.Join(argv, " "); !strings.Contains(joined, "--disallowedTools Agent,Task") {
		t.Fatalf("argv does not deny the Agent tool: %q", joined)
	}
}

func TestExecArgvRequiresSession(t *testing.T) {
	if _, err := execArgv(runtime.Spec{LoopID: "abc"}, "rulo-ws-abc", nil, ""); err == nil {
		t.Fatal("want the claude.Args session error to propagate")
	}
}

// A workstation made again after the rename takes the new name, mounts
// the volume the loop has under the old one, and carries both label sets
// (ADR-0074).
func TestRunArgv(t *testing.T) {
	spec := runtime.Spec{LoopID: "abc", LoopName: "greeter", MemMB: 4096, CPUs: 2}
	got := runArgv(spec, "spool-ws-abc", "spool-workstation", []string{"--network", "spool-egress"})
	want := []string{
		"run", "--pull=never", "--detach", "--init",
		"--name", "rulo-ws-abc",
		"--restart", "unless-stopped",
		"--volume", "spool-ws-abc:/home/loop",
		"--cap-drop", "NET_RAW",
		"--network", "spool-egress",
		"--label", "rulo.loop.id=abc",
		"--label", "spool.loop.id=abc",
		"--label", "rulo.loop.name=greeter",
		"--label", "spool.loop.name=greeter",
		"--label", "rulo.ws.posture=--cap-drop NET_RAW --network spool-egress",
		"--label", "spool.ws.posture=--cap-drop NET_RAW --network spool-egress",
		"--memory", "4096m",
		"--cpus", "2",
		"spool-workstation", "sleep", "infinity",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("runArgv = %q, want %q", got, want)
	}
}

func TestRunArgvImageOverrideAndNoLimits(t *testing.T) {
	spec := runtime.Spec{LoopID: "abc", Image: "custom:tag"}
	got := strings.Join(runArgv(spec, "rulo-ws-abc", "spool-workstation", nil), " ")
	if !strings.Contains(got, "custom:tag sleep infinity") {
		t.Fatalf("per-loop image not honoured: %q", got)
	}
	if strings.Contains(got, "--memory") || strings.Contains(got, "--cpus") {
		t.Fatalf("zero limits must produce no limit flags: %q", got)
	}
}

// A workstation behind the wall gets the proxy in its exec env and sits on
// its loop network, with no other workstation; one in front of it (no proxy image configured) keeps the
// host-gateway alias it used to reach the hub directly.
func TestEgressShapesTheWorkstation(t *testing.T) {
	walledRT := &Runtime{egressImage: "spool-egress", mcpPort: "8081"}
	argv, err := execArgv(runtime.Spec{LoopID: "abc", SessionID: "sess-1"}, "rulo-ws-abc", walledRT.egressEnv(), "")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(argv, " ")
	for _, want := range []string{
		"--env HTTPS_PROXY=http://spool-egress-proxy:3128",
		"--env http_proxy=http://spool-egress-proxy:3128",
		"--env NO_PROXY=localhost,127.0.0.1,::1",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("exec env missing %q: %q", want, joined)
		}
	}

	open := (&Runtime{}).workstationNetworkArgs(runtime.Spec{LoopID: "abc"})
	if !reflect.DeepEqual(open, []string{"--add-host", "host.docker.internal:host-gateway"}) {
		t.Errorf("without a proxy image the workstation must keep its own way to the hub, got %q", open)
	}
	walled := walledRT.workstationNetworkArgs(runtime.Spec{LoopID: "abc"})
	if !reflect.DeepEqual(walled, []string{"--network", "spool-egress-loop-abc"}) {
		t.Errorf("walled workstation networkArgs = %q", walled)
	}
}

func TestEgressProxyRunArgv(t *testing.T) {
	rt := &Runtime{egressImage: "spool-egress", mcpPort: "8081", fleetEgress: []string{"internal.example"}}
	got := strings.Join(rt.egressRunArgv("sha256:1"), " ")
	if rt.egressSpecHash("sha256:1") == (&Runtime{egressImage: "spool-egress", mcpPort: "9091"}).egressSpecHash("sha256:1") {
		// a proxy's run arguments are fixed at creation, so a moved hub has
		// to be visible as a different spec or the old wall would be kept
		t.Error("the spec hash must change when the hub moves")
	}
	if rt.egressSpecHash("sha256:1") == rt.egressSpecHash("sha256:2") {
		// a rebuilt image keeps its tag, so only its ID tells it apart (#715)
		t.Error("the spec hash must change when the proxy image is rebuilt")
	}
	if suite := (&Runtime{egressImage: "spool-egress-itest"}); suite.egressNetwork() != "spool-egress-itest" ||
		suite.egressContainer() != "spool-egress-itest-proxy" {
		// two fleets on one daemon must not share a wall
		t.Errorf("a second proxy image must get its own network and container, got %s/%s",
			suite.egressNetwork(), suite.egressContainer())
	}
	for _, want := range []string{
		"--network spool-egress",
		"--restart unless-stopped",
		"--add-host host.docker.internal:host-gateway",
		"spool-egress --listen :3128 --fleet-file /spool-egress-fleet.json",
		// the hub's MCP port is allowlisted and no other, so an allowlisted
		// gateway is not a tunnel to the operator's machine — its API port
		// included (#238)
		"--allow host.docker.internal:8081",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("proxy run argv missing %q: %q", want, got)
		}
	}
	// the operator's extra hosts go in the proxy's file, so changing them
	// recreates nothing (#542)
	if strings.Contains(got, "internal.example") {
		t.Errorf("proxy run argv carries a fleet host: %q", got)
	}
}

// The fleet's workstations are found under either label set: l1 and l2
// from before the rename, l3 made since with both (ADR-0074).
func TestParseFleet(t *testing.T) {
	out := []byte(`
{"Labels":"spool.loop.id=l1,spool.loop.name=greeter","State":"running","Status":"Up 3 hours"}
{"Labels":"spool.loop.name=dead,spool.loop.id=l2","State":"exited","Status":"Exited (137) 3 minutes ago"}
{"Labels":"rulo.loop.id=l3,rulo.loop.name=new,spool.loop.id=l3,spool.loop.name=new","State":"running","Status":"Up 1 minute"}
{"Labels":"other=x","State":"running","Status":"Up 1 hour"}
not json
`)
	fleet := parseFleet(out)
	if len(fleet) != 3 || !fleet["l3"].Up {
		t.Fatalf("fleet = %+v, want 3 workstations, l3 up", fleet)
	}
	if up := fleet["l1"]; !up.Up || up.Detail != "" {
		t.Fatalf("l1 = %+v, want up with no detail", up)
	}
	if down := fleet["l2"]; down.Up || !strings.Contains(down.Detail, "Exited (137)") {
		t.Fatalf("l2 = %+v, want down with docker's status as detail", down)
	}
}

func TestNotFoundClassification(t *testing.T) {
	cases := []struct {
		stderr string
		want   bool
	}{
		{"Error: No such object: spool-ws-abc", true},
		{"Error response from daemon: No such container: spool-ws-abc", true},
		{"Error response from daemon: get spool-ws-abc: no such volume", true},
		{"Cannot connect to the Docker daemon", false},
	}
	for _, testCase := range cases {
		err := &cliError{subcommand: "inspect", exitCode: 1, stderr: testCase.stderr, err: errors.New("exit status 1")}
		if notFound(err) != testCase.want {
			t.Errorf("notFound(%q) = %v, want %v", testCase.stderr, !testCase.want, testCase.want)
		}
	}
	if notFound(exec.ErrNotFound) {
		t.Error("a non-CLI error must not classify as not-found")
	}
}

func contains(list []string, item string) bool {
	for _, entry := range list {
		if entry == item {
			return true
		}
	}
	return false
}

// TestExecPinsTheHook: a workstation's claude runs the hook the image
// carries, pinned through --settings (ADR-0042).
func TestExecPinsTheHook(t *testing.T) {
	argv, err := execArgv(runtime.Spec{LoopID: "abc", SessionID: "sess-1"}, "rulo-ws-abc", nil, WorkstationHook)
	if err != nil {
		t.Fatal(err)
	}
	at := slices.Index(argv, "--settings")
	if at < 0 || !strings.Contains(argv[at+1], WorkstationHook) || !strings.Contains(argv[at+1], `"disableAllHooks":false`) {
		t.Fatalf("the hook is not pinned: %q", argv)
	}
}

// TestEveryRunRefusesToPull pins ADR-0052: the hub runs only
// images the operator put on the host, so every `docker run` it issues says
// --pull=never. Docker's default would fetch a missing image by name, and
// whether that ever reached a registry would then rest on the name. The
// check reads the package's source, so a run added later is held to it too:
// every "run" literal counts, and the argument after it must be
// --pull=never, so a run whose flags are appended later fails too.
func TestEveryRunRefusesToPull(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	run := regexp.MustCompile(`"run"\s*[,}]?\s*("[^"]*")?`)
	runs := 0
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range run.FindAllSubmatch(source, -1) {
			runs++
			if string(match[1]) != `"--pull=never"` {
				t.Errorf("%s: docker run without --pull=never first: %s", file, match[0])
			}
		}
	}
	if runs < 5 {
		t.Fatalf("found %d docker runs, want at least the 5 the runtime issues; has the argv's shape changed?", runs)
	}
}

// A wake with an MCP config starts claude in one exec that writes the config
// first: owner-only, with the config crossing as a value-less --env rather
// than argv, and gone from the env claude runs with (#1133).
func TestExecArgvWritesTheMCPConfigBeforeClaude(t *testing.T) {
	config := `{"mcpServers":{"spool":{"headers":{"Authorization":"Bearer hub-token-for-test"}}}}`
	argv, err := execArgv(runtime.Spec{LoopID: "abc", SessionID: "sess-1", MCPConfig: config}, "rulo-ws-abc", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if joined := strings.Join(argv, " "); strings.Contains(joined, "hub-token-for-test") {
		t.Fatalf("the MCP config leaked into argv: %q", joined)
	}
	container := slices.Index(argv, "rulo-ws-abc")
	if container < 2 || argv[container-2] != "--env" || argv[container-1] != mcpConfigEnv {
		t.Fatalf("want the config as a value-less --env %s before the container: %q", mcpConfigEnv, argv)
	}
	inner := argv[container+1:]
	if len(inner) < 4 || inner[0] != "sh" || inner[1] != "-c" || inner[3] != "claude" ||
		!slices.Contains(inner, "--mcp-config") {
		t.Fatalf("want sh -c <script> claude <claude's args>: %q", inner)
	}

	// The script itself, run here with the workstation's path moved into a
	// temporary home and a claude that reports what it was started with.
	dir := t.TempDir()
	target := filepath.Join(dir, ".rulo-mcp.json")
	fake := filepath.Join(dir, "claude")
	report := "#!/bin/sh\necho \"umask=$(umask) mcp=${" + mcpConfigEnv + "-unset} args=$*\"\n"
	if err := os.WriteFile(fake, []byte(report), 0o755); err != nil {
		t.Fatal(err)
	}
	// the umask a workstation's shell starts with, which claude must keep
	script := "umask 022; " + strings.ReplaceAll(inner[2], mcpConfigPath, target)
	cmd := exec.Command("sh", append([]string{"-c", script}, inner[3:]...)...)
	cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), mcpConfigEnv+"="+config)
	got, err := cmd.Output()
	if err != nil {
		t.Fatalf("the script failed: %v", err)
	}
	written, err := os.ReadFile(target)
	if err != nil || string(written) != config {
		t.Fatalf("config written = %q (%v), want %q", written, err, config)
	}
	if info, _ := os.Stat(target); info.Mode().Perm() != 0o600 {
		t.Errorf("config mode = %v, want owner-only", info.Mode().Perm())
	}
	if !strings.Contains(string(got), "mcp=unset") || !strings.Contains(string(got), "args=") ||
		!strings.Contains(string(got), "--session-id sess-1") {
		t.Errorf("claude was started with %q; want the config unset and its own args", got)
	}
	if strings.Contains(string(got), "umask=0077") {
		t.Errorf("claude inherited the config's umask: %q", got)
	}
}

// A session reaches the relay on the proxy by its container name, which
// NO_PROXY names too; with the wall down there is no relay. The session's
// NO_PROXY follows the wall's in the exec argv, so it is the one in force.
func TestTraceRelayEnv(t *testing.T) {
	if env := (&Runtime{}).TraceRelayEnv(); env != nil {
		t.Errorf("with the wall down, TraceRelayEnv = %v, want nil", env)
	}
	walled := &Runtime{egressImage: "spool-egress"}
	env := walled.TraceRelayEnv()
	want := map[string]string{
		"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "http://spool-egress-proxy:4318/v1/traces",
		"NO_PROXY":                           "localhost,127.0.0.1,::1,spool-egress-proxy",
		"no_proxy":                           "localhost,127.0.0.1,::1,spool-egress-proxy",
	}
	if !maps.Equal(env, want) {
		t.Errorf("TraceRelayEnv = %v\nwant %v", env, want)
	}
	argv, err := execArgv(runtime.Spec{LoopID: "abc", SessionID: "sess-1", Env: env}, "rulo-ws-abc", walled.egressEnv(), "")
	if err != nil {
		t.Fatal(err)
	}
	wall := slices.Index(argv, "NO_PROXY=localhost,127.0.0.1,::1")
	session := slices.Index(argv, "NO_PROXY")
	if wall < 0 || session < wall {
		t.Errorf("the session's NO_PROXY (at %d) must follow the wall's (at %d): %q", session, wall, argv)
	}
}
