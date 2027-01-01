//go:build integration

// Package itest is tier 2 (docs/QUALITY.md): the real spool binary driven over
// HTTP, with fakeclaude standing in for the claude CLI. Build both first —
// `make itest` does.
package itest

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

type server struct {
	t *testing.T
	// baseURL is the operator's API; mcpURL is the loop-facing listener,
	// which serves /mcp and nothing else (#238).
	baseURL string
	mcpURL  string
	// cloudURL is the cloud listener, empty unless the hub was started
	// with --cloud-listen (ADR-0056).
	cloudURL string
	cmd      *exec.Cmd
	// exited closes when the orchestrator process has been reaped and its
	// output fully copied, and exitErr then says how it ended.
	exited  chan struct{}
	exitErr error
	dataDir string
	fkState string
	// operatorToken is the credential the hub minted into this server's data
	// directory at boot; every /api request carries it (#239).
	operatorToken string
	// logPath holds everything the orchestrator wrote to stderr: a test
	// reads it back and asserts on it (#150), and a failed test prints it.
	// It is not echoed to the shared stderr, where the logs of tests running
	// in parallel would interleave (#182).
	logPath string
}

// log returns everything the orchestrator has logged so far.
func (s *server) log() string {
	s.t.Helper()
	b, err := os.ReadFile(s.logPath)
	if err != nil {
		s.t.Fatalf("read orchestrator log: %v", err)
	}
	return string(b)
}

// logged reports whether the orchestrator logs want within a few seconds.
// The hub's output reaches logPath through a pipe a goroutine copies, so a
// line the hub wrote before answering a request can land in the file just
// after the answer: read straight after one, log() can miss it.
func (s *server) logged(want string) bool {
	s.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(s.log(), want); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			return false
		}
	}
	return true
}

func repoRoot(t *testing.T) string {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Dir(wd)
}

// startServer spawns spool pinned to the bare runtime: on a docker-equipped
// machine, auto would default new loops to docker workstations the plain
// engine tests don't want.
func startServer(t *testing.T, dataDir string) *server {
	t.Helper()
	return startServerArgs(t, dataDir, "--runtime", "bare")
}

// startServerArgs spawns spool with the harness plumbing plus extra flags
// (the docker suites pick their runtime and image this way), with both
// listeners on loopback.
func startServerArgs(t *testing.T, dataDir string, extraArgs ...string) *server {
	t.Helper()
	return startServerOn(t, dataDir, "127.0.0.1", extraArgs...)
}

// startServerOn is startServerArgs with a say in where the loop-facing
// listener binds. Only the docker suites need it off loopback — a workstation
// reaches the hub over the bridge — and this is a PR's worth of argument that
// what binds where is the security property, so the bridge is asked for
// where it is needed rather than taken everywhere (#238). An empty mcpHost
// names no address and leaves the choice to the hub, as an operator who
// passes no --mcp-listen does (#475).
func startServerOn(t *testing.T, dataDir, mcpHost string, extraArgs ...string) *server {
	t.Helper()
	return startHub(t, dataDir, mcpHost, "", extraArgs...)
}

// startServerHome spawns spool on the bare runtime with no --data-dir and
// HOME set to home, so the hub picks its own data directory, as an operator
// who names none gets. dataDir is the one it is expected to pick, which the
// harness keeps its own files in.
func startServerHome(t *testing.T, home, dataDir string) *server {
	t.Helper()
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	return startHub(t, dataDir, "127.0.0.1", home, "--runtime", "bare")
}

// startHub is startServerOn with a home: when home is set the hub gets no
// --data-dir and runs with HOME=home.
func startHub(t *testing.T, dataDir, mcpHost, home string, extraArgs ...string) *server {
	t.Helper()
	return startHubRunAs(t, "", dataDir, mcpHost, home, extraArgs...)
}

// startHubRunAs is startHub with argv[0] set to runAs, the name the binary
// answers to (ADR-0074); "" keeps bin/rulo's own path.
func startHubRunAs(t *testing.T, runAs, dataDir, mcpHost, home string, extraArgs ...string) *server {
	t.Helper()
	root := repoRoot(t)
	hubBin := filepath.Join(root, "bin", "rulo")
	fakeBin := filepath.Join(root, "bin", "fakeclaude")
	for _, b := range []string{hubBin, fakeBin} {
		if _, err := os.Stat(b); err != nil {
			t.Fatalf("%s missing — run via `make itest`", b)
		}
	}

	// The API always stays on loopback, where nothing inside the wall can go.
	// Both ports are the kernel's pick, made by the hub as it binds, and read
	// back from its log: nothing is reserved here and released, so nothing
	// else on the machine can take a port before the hub has it (#344).
	fkState := filepath.Join(dataDir, "fkstate")
	// registered before the hub's stop, so it runs after it: no VM starts
	// once it is waiting
	t.Cleanup(func() { settleCloudVMs(t, fkState) })
	args := []string{"--listen", "127.0.0.1:0"}
	if mcpHost == "" {
		// the hub's own choice, as an operator who names none gets (#475)
		args = append(args, "--mcp-port", "0")
	} else {
		args = append(args, "--mcp-listen", net.JoinHostPort(mcpHost, "0"))
	}
	if home == "" {
		args = append(args, "--data-dir", dataDir)
	}
	args = append(args,
		"--claude-bin", fakeBin,
		"--partial-messages=false",
		// never the checkout's own Langfuse file, which a
		// developer who ran the setup script has (#1388); a test that
		// wants one passes its own, and the last flag wins
		"--langfuse-env", filepath.Join(dataDir, "no-langfuse.env"),
		// a lift lets its loops go a second apart, not the production
		// 30s (#1982); a test of the spacing passes its own
		"--release-interval-sec", "1",
	)
	args = append(args, extraArgs...)
	cmd := exec.Command(hubBin, args...)
	if runAs != "" {
		cmd.Args[0] = runAs
	}
	// Each hub gets its own file: a test that restarts its hub over the same
	// data directory keeps the first hub's log for when it fails.
	logFile, err := os.CreateTemp(dataDir, "spool-*.log")
	if err != nil {
		t.Fatal(err)
	}
	logPath := logFile.Name()
	t.Cleanup(func() { logFile.Close() })

	// Claude's config dir is the hub's own: a bare loop's auto-memory is
	// read from there (#624), and a test must never read the real one.
	// The hub runs as on an operator's desktop, with a browser to open: one
	// that writes down what it was asked to open (browserOpened).
	browser := filepath.Join(dataDir, "browser")
	if err := os.WriteFile(browser, []byte("#!/bin/sh\necho \"$@\" >> '"+filepath.Join(dataDir, "browser-opened")+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd.Env = append(os.Environ(), "FAKECLAUDE_STATE="+fkState, "CLAUDE_CONFIG_DIR="+claudeConfigDir(dataDir), "BROWSER="+browser)
	if home != "" {
		cmd.Env = append(cmd.Env, "HOME="+home)
	}
	output, listening, copied := watchListening(logFile)
	cmd.Stdout = output
	cmd.Stderr = cmd.Stdout
	// Wait copies the hub's output through a pipe after the hub is gone;
	// the delay bounds that if a child ever holds the pipe open.
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	s := &server{
		t:       t,
		cmd:     cmd,
		exited:  make(chan struct{}),
		dataDir: dataDir,
		fkState: fkState,
		logPath: logPath,
	}
	go func() {
		s.exitErr = cmd.Wait()
		_ = output.Close()
		<-copied
		close(s.exited)
	}()
	t.Cleanup(s.stop)

	deadline := time.Now().Add(10 * time.Second)
	select {
	case bound := <-listening:
		mcpHost, mcpPort, _ := net.SplitHostPort(bound.mcpAddr)
		if mcpHost == "" || net.ParseIP(mcpHost).IsUnspecified() {
			mcpHost = "127.0.0.1"
		}
		s.baseURL = "http://" + bound.addr
		s.mcpURL = "http://" + net.JoinHostPort(mcpHost, mcpPort)
		if bound.cloudAddr != "" {
			s.cloudURL = "http://" + bound.cloudAddr
		}
	case <-s.exited:
		// A hub that refused its flags looks, at the deadline, just like
		// one that was slow to start; only this says which it was (#280).
		t.Fatalf("server exited before it said where it listens (%v); its log follows", s.exitErr)
	case <-time.After(time.Until(deadline)):
		t.Fatal("server did not say where it listens within 10s")
	}
	for time.Now().Before(deadline) {
		select {
		case <-s.exited:
			// A hub that refused its flags looks, at the deadline, just like
			// one that was slow to start; only this says which it was (#280).
			t.Fatalf("server exited before it became healthy (%v); its log follows", s.exitErr)
		default:
		}
		resp, err := http.Get(s.baseURL + "/api/health")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				// Health is the one route that answers before a caller has a
				// credential, which is also what makes it the right place to
				// wait: by the time it answers, the token file exists.
				s.operatorToken = readOperatorToken(t, dataDir)
				return s
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("server did not become healthy within 10s")
	return nil
}

// readOperatorToken reads the credential the hub minted for this data
// directory. A test is the operator here, and it reads the token from where
// the operator would (#239).
func readOperatorToken(t *testing.T, dataDir string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dataDir, "operator-token"))
	if err != nil {
		t.Fatalf("operator token: %v", err)
	}
	return strings.TrimSpace(string(b))
}

// port is the port of one of this server's URLs, for a probe that has to name
// it from outside the process.
func (s *server) port(rawURL string) string {
	s.t.Helper()
	_, port, err := net.SplitHostPort(strings.TrimPrefix(rawURL, "http://"))
	if err != nil {
		s.t.Fatalf("port of %q: %v", rawURL, err)
	}
	return port
}

// boundAddrs is where a hub says it listens, from its "rulo listening" line.
type boundAddrs struct{ addr, mcpAddr, cloudAddr string }

// watchListening passes a hub's output through to out and reports the
// addresses on its "rulo listening" line, the one place a port of 0 is
// resolved (#344). Close the returned writer once the hub has exited; copied
// closes once the last of its output has reached out.
func watchListening(out io.Writer) (io.WriteCloser, <-chan boundAddrs, <-chan struct{}) {
	reader, writer := io.Pipe()
	listening := make(chan boundAddrs, 1)
	copied := make(chan struct{})
	go func() {
		defer close(copied)
		scanner := bufio.NewScanner(reader)
		scanner.Buffer(make([]byte, 64*1024), 1024*1024)
		said := false
		for scanner.Scan() {
			line := scanner.Text()
			_, _ = fmt.Fprintln(out, line)
			if said || !strings.Contains(line, `msg="rulo listening"`) {
				continue
			}
			var bound boundAddrs
			for _, field := range strings.Fields(line) {
				if value, ok := strings.CutPrefix(field, "addr="); ok {
					bound.addr = value
				} else if value, ok := strings.CutPrefix(field, "mcp_addr="); ok {
					bound.mcpAddr = value
				} else if value, ok := strings.CutPrefix(field, "cloud_addr="); ok && value != `""` {
					bound.cloudAddr = value
				}
			}
			listening <- bound
			said = true
		}
		// drain whatever a line too long to scan left behind, so the hub
		// never blocks writing its log
		_, _ = io.Copy(out, reader)
	}()
	return writer, listening, copied
}

func (s *server) stop() {
	if s.cmd.Process == nil {
		return
	}
	_ = s.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-s.exited:
	case <-time.After(10 * time.Second):
		_ = s.cmd.Process.Kill()
		<-s.exited
	}
	if s.t.Failed() {
		s.t.Logf("spool log (%s):\n%s", s.logPath, s.log())
	}
}

// claudeConfigDir is the Claude config dir the hub over dataDir runs with.
func claudeConfigDir(dataDir string) string { return filepath.Join(dataDir, "claude-config") }

func (s *server) do(method, path string, body any) (*http.Response, []byte) {
	s.t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			s.t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req, err := http.NewRequest(method, s.baseURL+path, rd)
	if err != nil {
		s.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.operatorToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	return resp, buf.Bytes()
}

// raw is do without the harness's credential: a request exactly as some
// other process or page would make it, for the tests that are about who is
// refused (#239). Headers are set verbatim, Host included.
func (s *server) raw(method, path string, body io.Reader, headers map[string]string) (*http.Response, []byte) {
	s.t.Helper()
	if body == nil {
		body = bytes.NewReader(nil)
	}
	req, err := http.NewRequest(method, s.baseURL+path, body)
	if err != nil {
		s.t.Fatal(err)
	}
	for k, v := range headers {
		if k == "Host" {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	return resp, buf.Bytes()
}

func (s *server) mustJSON(method, path string, body any, out any) {
	s.t.Helper()
	resp, data := s.do(method, path, body)
	if resp.StatusCode >= 300 {
		s.t.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, data)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			s.t.Fatalf("%s %s: decode: %v (%s)", method, path, err, data)
		}
	}
}

type loopView struct {
	ID                  string  `json:"id"`
	Name                string  `json:"name"`
	State               string  `json:"state"`
	CurrentSessionID    string  `json:"current_session_id"`
	Status              string  `json:"status"`
	Subagents           string  `json:"subagents"`
	Runtime             string  `json:"runtime"`
	WorkspacePath       string  `json:"workspace_path"`
	WorkstationUp       bool    `json:"workstation_up"`
	Rehoming            bool    `json:"rehoming"`
	DownReason          string  `json:"down_reason"`
	ContextTokens       int     `json:"context_tokens"`
	ContextLimitTokens  int     `json:"context_limit_tokens"`
	WorkstationDetail   string  `json:"workstation_detail"`
	NextTickAt          int64   `json:"next_tick_at"`
	CostToday           float64 `json:"cost_today_usd"`
	Undelivered         int     `json:"undelivered"`
	OwnerDMReady        bool    `json:"owner_dm_ready"`
	OwnerUsername       string  `json:"owner_username"`
	OwnerUser           string  `json:"owner_user"`
	OwnerReachable      bool    `json:"owner_reachable"`
	OwnerUnreachableWhy string  `json:"owner_unreachable_why"`
	OwnerUnclaimed      *struct {
		Surface string `json:"surface"`
		Name    string `json:"name"`
	} `json:"owner_unclaimed"`
	Mission         string  `json:"mission"`
	TGBotUsername   string  `json:"tg_bot_username"`
	Team            string  `json:"team"`
	Model           string  `json:"model"`
	ModelRefusal    string  `json:"model_refusal"`
	ResolvedModel   string  `json:"resolved_model"`
	CappedUntil     int64   `json:"capped_until"`
	DailyCapReached bool    `json:"daily_cap_reached"`
	UsageLimited    bool    `json:"usage_limited"`
	ReleasePending  bool    `json:"release_pending"`
	DailyCapUSD     float64 `json:"daily_cap_usd"`
	ClaudeLogin     string  `json:"claude_login"`
	EffectiveLogin  string  `json:"effective_claude_login"`
	LoginFrom       string  `json:"claude_login_from"`
	Doing           string  `json:"doing"`
	DoingAt         int64   `json:"doing_at"`
	Problems        []struct {
		Symptom string `json:"symptom"`
		Since   int64  `json:"since"`
	} `json:"problems"`
	Health string `json:"health"`
	// Containment is the one chosen, WorkstationContainment the one the
	// workstation runs under now (ADR-0077).
	Containment            string `json:"containment"`
	WorkstationContainment string `json:"workstation_containment"`
}

type turn struct {
	ID             string  `json:"id"`
	SessionID      string  `json:"session_id"`
	Trigger        string  `json:"trigger"`
	StartedAt      int64   `json:"started_at"`
	EndedAt        int64   `json:"ended_at"`
	IsError        bool    `json:"is_error"`
	ResultText     string  `json:"result_text"`
	CostUSD        float64 `json:"cost_usd"`
	SessionCostUSD float64 `json:"session_cost_usd"`
	ContextTokens  int     `json:"context_tokens"`
}

// fleetChannel is the channel every test loop is put in, as an upgraded
// hub's loops are in the fleet channel it became (ADR-0068): a test fleet
// is built to talk. A test that wants a loop in no channel overrides
// "fleet" with false; the key is the harness's own and never reaches the
// server.
const fleetChannel = "fleet"

// createLoop makes a loop with fast-test defaults; overrides merge on top.
func (s *server) createLoop(name string, overrides map[string]any) {
	s.t.Helper()
	req := map[string]any{
		"name":              name,
		"mission":           "integration test loop",
		"tick_interval_sec": 3600,
		"min_wake_sec":      60,
		"idle_timeout_sec":  2,
	}
	for k, v := range overrides {
		req[k] = v
	}
	inFleet := req["fleet"] != false
	delete(req, "fleet")
	s.mustJSON("POST", "/api/loops", req, nil)
	if inFleet {
		s.joinChannel(fleetChannel, name)
	}
}

// joinChannel puts a loop in a hub channel, making the channel first if
// the hub has none of that name.
func (srv *server) joinChannel(channel, loop string) {
	srv.t.Helper()
	if resp, _ := srv.do("GET", "/api/channels/"+channel, nil); resp.StatusCode == 404 {
		srv.mustJSON("POST", "/api/channels", map[string]any{"name": channel}, nil)
	}
	srv.mustJSON("PUT", "/api/channels/"+channel+"/loops/"+loop, nil, nil)
}

func (s *server) message(loop, text string) {
	s.t.Helper()
	s.mustJSON("POST", "/api/loops/"+loop+"/message",
		map[string]any{"author": "itest", "text": text}, nil)
}

func (s *server) loop(name string) loopView {
	s.t.Helper()
	var v loopView
	s.mustJSON("GET", "/api/loops/"+name, nil, &v)
	return v
}

func (s *server) turns(name string) []turn {
	s.t.Helper()
	var ts []turn
	s.mustJSON("GET", "/api/loops/"+name+"/turns?limit=50", nil, &ts)
	return ts
}

// completed returns finished turns, oldest first is not guaranteed — callers
// match by predicate, not position.
func (s *server) completed(name string) []turn {
	var out []turn
	for _, t := range s.turns(name) {
		if t.EndedAt > 0 {
			out = append(out, t)
		}
	}
	return out
}

func (s *server) waitTurn(name string, timeout time.Duration, pred func(turn) bool) turn {
	s.t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		for _, t := range s.completed(name) {
			if pred(t) {
				return t
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	s.t.Fatalf("no matching completed turn for %s within %s; turns: %s", name, timeout, dump(s.completed(name)))
	return turn{}
}

// waitRunningTurn waits for a turn that has started and not finished — the
// only way to catch a loop in the middle of one.
func (s *server) waitRunningTurn(name string, timeout time.Duration, pred func(turn) bool) turn {
	s.t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		for _, t := range s.turns(name) {
			if t.EndedAt == 0 && pred(t) {
				return t
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	s.t.Fatalf("no matching running turn for %s within %s; turns: %s", name, timeout, dump(s.turns(name)))
	return turn{}
}

func (s *server) waitState(name, state string, timeout time.Duration) {
	s.t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if s.loop(name).State == state {
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
	s.t.Fatalf("loop %s never reached state %q (now %q)", name, state, s.loop(name).State)
}

type hubEvent struct {
	ID      int64  `json:"id"`
	Type    string `json:"type"`
	Subtype string `json:"subtype"`
	Payload string `json:"payload"`
	TurnID  string `json:"turn_id"`
}

// eventsQuery reads the events endpoint with a raw query string, so a test
// can ask for a particular window rather than the helper's default page.
func (s *server) eventsQuery(name, query string) []hubEvent {
	s.t.Helper()
	var events []hubEvent
	s.mustJSON("GET", "/api/loops/"+name+"/events?"+query, nil, &events)
	return events
}

// turnInputs maps each turn to the envelope texts injected into it, read
// from the recorded envelope events — the actual inputs a turn received,
// independent of whatever its scripted reply claims.
func (s *server) turnInputs(name string) map[string][]string {
	s.t.Helper()
	events := s.eventsQuery(name, "limit=500")
	out := map[string][]string{}
	for _, e := range events {
		if e.Type != "envelope" || e.TurnID == "" {
			continue
		}
		var env struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(e.Payload), &env); err == nil {
			out[e.TurnID] = append(out[e.TurnID], env.Text)
		}
	}
	return out
}

// hasEvent waits for a hub event of the given subtype on a loop.
func (s *server) hasEvent(name, subtype string, timeout time.Duration) bool {
	s.t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var events []hubEvent
		s.mustJSON("GET", "/api/loops/"+name+"/events?limit=200", nil, &events)
		for _, e := range events {
			if e.Subtype == subtype {
				return true
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	return false
}

func dump(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func sessionIDs(ts []turn) map[string]bool {
	out := map[string]bool{}
	for _, t := range ts {
		if t.SessionID != "" {
			out[t.SessionID] = true
		}
	}
	return out
}

// workspaceWithScript makes a plain-dir workspace containing a .fakeclaude
// script so the loop's replies are deterministic.
func workspaceWithScript(t *testing.T, lines string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".fakeclaude"), []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// firstTurnWait bounds the wait from a loop's creation to its first turn.
// Nothing in that path waits on purpose, but a loaded runner can take a
// while to schedule, wake and spawn, so the bound is generous (#714).
const firstTurnWait = 90 * time.Second

// scriptLoop gives a loop its turn script through the env-var the engine
// injects into every exec, which is the only route into a contained loop: its
// working directory is inside its workstation, where the test cannot write a
// .fakeclaude file (#117).
//
// A process carries the env it was born with, so setting the variable is
// not enough: the creation tick's wake may already be in flight, and it would
// answer — and keep answering, for as long as it stays awake — from before
// the script existed. So this waits for that first wake to finish and its
// process to exit, after which the next spawn reads the script.
func (s *server) scriptLoop(name, script string) {
	s.t.Helper()
	s.setLoopEnv(name, "FAKECLAUDE_SCRIPT", script)
	s.waitTurn(name, firstTurnWait, func(turn) bool { return true })
	s.waitState(name, "asleep", 90*time.Second)
}

// setLoopEnv sets a variable in one loop's env: an env-var connection
// private to the loop, which the hub names and attaches to it (ADR-0043).
// Setting it again gives that connection the new value, which ends the
// session that held the old one (#609).
func (s *server) setLoopEnv(loop, env, value string) {
	s.t.Helper()
	var list []connectionJSON
	s.mustJSON("GET", "/api/connections", nil, &list)
	for _, connection := range list {
		if connection.OwnerLoop == loop && connection.Config.Env == env {
			s.mustJSON("PUT", "/api/connections/"+connection.Name+"/secret", map[string]any{"value": value}, nil)
			return
		}
	}
	s.mustJSON("POST", "/api/connections", map[string]any{
		"kind": "env-var", "config": map[string]any{"env": env}, "secret": value, "owner_loop": loop,
	}, nil)
}

// wipeDir empties a directory without removing it (simulates lost claude
// session files).
func wipeDir(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			t.Fatal(err)
		}
	}
}

// settleCloudVMs ends every turn still running in fakeclaude's cloud VMs.
// A VM runs detached from the hub and outlives it, and one held when the
// test returns would otherwise be let go by t.TempDir's own removal of
// the hold, and write into its session's directory while that removal is
// still under way (#1153). Its hooks then retry their posts to the stopped
// hub for half a minute, so the turn is killed, not waited for: each lock
// names its turn's pid, which leads the turn's process group.
func settleCloudVMs(t *testing.T, fkState string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(fkState, "cloud")); err != nil {
		return // no VM was started
	}
	// a turn waiting on another's lock takes it within 20ms of its release,
	// so the VMs are settled once two looks a little apart find none held
	quiet := 0
	for deadline := time.Now().Add(10 * time.Second); quiet < 2; time.Sleep(100 * time.Millisecond) {
		locks, _ := filepath.Glob(filepath.Join(fkState, "cloud", "*", "turn.lock"))
		if len(locks) == 0 {
			quiet++
			continue
		}
		quiet = 0
		for _, lock := range locks {
			raw, _ := os.ReadFile(lock)
			pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
			if err != nil || pid <= 0 {
				continue // taken a moment ago, and its pid not written yet
			}
			if !running(pid) {
				_ = os.Remove(lock) // its turn is gone
				continue
			}
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		}
		if time.Now().After(deadline) {
			t.Errorf("a cloud VM's turn still runs in %s: %v", fkState, locks)
			return
		}
	}
}

// running reports whether the process pid is alive: a zombie, which a
// parent that let it go never reaps, is not.
func running(pid int) bool {
	if syscall.Kill(pid, 0) != nil {
		return false
	}
	stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return true // no /proc to say otherwise
	}
	_, state, _ := strings.Cut(string(stat), ") ")
	return !strings.HasPrefix(state, "Z")
}

// bindRoom binds a loop's room on a surface to one of its channels, as the
// operator does from the loop page: no room binds itself (ADR-0068).
func (srv *server) bindRoom(loop, surface, roomID, channel string) {
	srv.t.Helper()
	srv.mustJSON("PUT", "/api/loops/"+loop+"/rooms",
		map[string]any{"surface": surface, "room_id": roomID, "channel": channel}, nil)
}
