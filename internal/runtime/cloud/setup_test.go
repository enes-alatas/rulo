package cloud

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// hookPost is one post the session's hook script made, as the hub's
// route would read it.
type hookPost struct {
	auth, hook, session, lines, script string
}

// hookInbox is a stand-in for the cloud listener's hook route that keeps
// every post. It answers the first posts with answers in order, and 204
// after them, or 200 with started when it is set and the post is a
// SessionStart; a 503 says to retry at once, so a test waits no backoff.
type hookInbox struct {
	mu      sync.Mutex
	posts   []hookPost
	answers []int
	started []byte
}

func (inbox *hookInbox) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != HooksPath || r.ParseMultipartForm(1<<20) != nil {
		http.Error(w, "bad post", http.StatusBadRequest)
		return
	}
	inbox.mu.Lock()
	defer inbox.mu.Unlock()
	inbox.posts = append(inbox.posts, hookPost{
		auth:    r.Header.Get("Authorization"),
		hook:    r.FormValue("hook"),
		session: r.FormValue("session"),
		lines:   r.FormValue("lines"),
		script:  r.FormValue("script"),
	})
	if len(inbox.answers) > 0 {
		answer := inbox.answers[0]
		inbox.answers = inbox.answers[1:]
		if answer == http.StatusServiceUnavailable {
			w.Header().Set("Retry-After", "0")
		}
		w.WriteHeader(answer)
		return
	}
	if inbox.started != nil && r.FormValue("session") != "" {
		_, _ = w.Write(inbox.started)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (inbox *hookInbox) taken() []hookPost {
	inbox.mu.Lock()
	defer inbox.mu.Unlock()
	return append([]hookPost(nil), inbox.posts...)
}

// setUpTestVM runs the setup script for the hub at mcpURL as a VM's
// would, in a fresh home, and returns that home.
func setUpTestVM(t *testing.T, mcpURL string) string {
	t.Helper()
	script, err := SetupScript(mcpURL)
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	cmd := exec.Command("sh", "-c", script)
	cmd.Env = append(os.Environ(), "HOME="+home)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the setup script: %v: %s", err, out)
	}
	return home
}

// runHook runs the hook script the setup wrote in home, as the CLI would,
// with input on stdin and the VM's session id, "" for a machine with no
// remote session.
func runHook(t *testing.T, home, event, input, remoteSession string) (stdout, stderr string) {
	t.Helper()
	cmd := exec.Command("sh", filepath.Join(home, hookFile), event)
	cmd.Dir = home
	cmd.Env = append(os.Environ(), "HOME="+home, "CLAUDE_ENV_FILE="+filepath.Join(home, "claude-env"),
		"CLAUDE_CODE_REMOTE_SESSION_ID="+remoteSession)
	cmd.Stdin = strings.NewReader(input)
	var out, errOut strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		t.Fatalf("the %s hook exited %v, want 0 whatever happens: %s", event, err, errOut.String())
	}
	return out.String(), errOut.String()
}

func TestSetupScriptConnectsTheSessionWithNoSecret(t *testing.T) {
	script, err := SetupScript("https://hub.example.test/mcp")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(script, "Authorization") || strings.Contains(script, "Bearer") {
		t.Error("the setup script carries a credential's header: the token is the environment's secret")
	}
	home := setUpTestVM(t, "https://hub.example.test/mcp")

	var user struct {
		MCPServers map[string]struct {
			Type    string            `json:"type"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	raw, _ := os.ReadFile(filepath.Join(home, ".claude.json"))
	if err := json.Unmarshal(raw, &user); err != nil {
		t.Fatalf("~/.claude.json: %v: %s", err, raw)
	}
	hubServer := user.MCPServers["rulo"]
	if hubServer.Type != "http" || hubServer.URL != "https://hub.example.test/mcp" || len(hubServer.Headers) != 1 ||
		hubServer.Headers[SessionHeader] != "${CLAUDE_CODE_REMOTE_SESSION_ID}" {
		t.Errorf("~/.claude.json registers %+v, want the hub's /mcp sending the session's ID and no token", hubServer)
	}

	var settings struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	raw, _ = os.ReadFile(filepath.Join(home, ".claude", "settings.json"))
	if err := json.Unmarshal(raw, &settings); err != nil {
		t.Fatalf("~/.claude/settings.json: %v: %s", err, raw)
	}
	start, stop, failure := settings.Hooks[HookSessionStart], settings.Hooks[HookStop], settings.Hooks[HookStopFailure]
	if len(start) != 1 || start[0].Matcher != "startup|compact|clear" || len(stop) != 1 || len(failure) != 1 ||
		!strings.Contains(start[0].Hooks[0].Command, hookFile+`" SessionStart`) || !strings.HasSuffix(stop[0].Hooks[0].Command, hookFile+`" Stop`) ||
		!strings.HasSuffix(failure[0].Hooks[0].Command, hookFile+`" StopFailure`) {
		t.Errorf("the hooks are %+v, want SessionStart on startup, compact and clear, Stop and StopFailure, each running the hook script", settings.Hooks)
	}
	if hook, err := os.ReadFile(filepath.Join(home, hookFile)); err != nil || !strings.Contains(string(hook), "https://hub.example.test/hooks") {
		t.Errorf("the hook script (%v) doesn't post to the hub's /hooks:\n%s", err, hook)
	}
}

// A machine's own settings are kept: the setup merges its entries in.
// The merge is python3's, which the cloud image has.
func TestSetupScriptMergesIntoTheFilesThere(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3 here to merge with")
	}
	script, err := SetupScript("https://hub.example.test/mcp")
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		".claude.json":          `{"userID":"synthetic","mcpServers":{"other":{"type":"stdio"}}}`,
		".claude/settings.json": `{"model":"opus","hooks":{"Notification":[]}}`,
	} {
		if err := os.WriteFile(filepath.Join(home, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("sh", "-c", script)
	cmd.Env = append(os.Environ(), "HOME="+home)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the setup script: %v: %s", err, out)
	}
	user, _ := os.ReadFile(filepath.Join(home, ".claude.json"))
	settings, _ := os.ReadFile(filepath.Join(home, ".claude", "settings.json"))
	for _, want := range []string{`"userID": "synthetic"`, `"other"`, `"rulo"`} {
		if !strings.Contains(string(user), want) {
			t.Errorf("~/.claude.json lost or lacks %s:\n%s", want, user)
		}
	}
	for _, want := range []string{`"model": "opus"`, `"Notification"`, `"SessionStart"`} {
		if !strings.Contains(string(settings), want) {
			t.Errorf("~/.claude/settings.json lost or lacks %s:\n%s", want, settings)
		}
	}
}

func TestSetupScriptRefusesAnAddressThatIsNotMCP(t *testing.T) {
	for _, address := range []string{"https://hub.example.test/", "hub.example.test/mcp", "ftp://hub.example.test/mcp"} {
		if _, err := SetupScript(address); err == nil {
			t.Errorf("SetupScript(%q) wrote a script", address)
		}
	}
}

func TestHooksPostTheSessionAndEachTurnsNewLines(t *testing.T) {
	inbox := &hookInbox{}
	hub := httptest.NewServer(inbox)
	defer hub.Close()
	dir := setUpTestVM(t, hub.URL+"/mcp")
	transcript := filepath.Join(t.TempDir(), "session.jsonl")
	stopInput := `{"hook_event_name":"Stop","transcript_path":"` + transcript + `","last_assistant_message":"pong"}`

	out, errOut := runHook(t, dir, HookSessionStart, `{"hook_event_name":"SessionStart","source":"startup"}`, "session_01synthetic")
	if out != "" || errOut != "" {
		t.Errorf("SessionStart printed %q and %q, want nothing: its output reaches the model", out, errOut)
	}
	if err := os.WriteFile(transcript, []byte("{\"n\":1}\n{\"n\":2}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runHook(t, dir, HookStop, stopInput, "session_01synthetic")
	appendLines(t, transcript, "{\"n\":3}\n")
	runHook(t, dir, HookStop, stopInput, "session_01synthetic")

	posts := inbox.taken()
	if len(posts) != 3 {
		t.Fatalf("the hub got %d posts, want 3: %+v", len(posts), posts)
	}
	for _, post := range posts {
		if post.auth != "" {
			t.Errorf("a post carried %q, want no token: the egress proxy adds the environment's secret", post.auth)
		}
	}
	if posts[0].session != "session_01synthetic" || !strings.Contains(posts[0].hook, `"source":"startup"`) {
		t.Errorf("SessionStart posted %+v, want the session id and the hook's input", posts[0])
	}
	if digest, err := ScriptDigest(hub.URL + "/mcp"); err != nil || posts[0].script != digest || posts[1].script != "" {
		t.Errorf("SessionStart sent script %q and Stop %q, want the setup script's digest %q (%v) on SessionStart alone", posts[0].script, posts[1].script, digest, err)
	}
	if posts[1].lines != "{\"n\":1}\n{\"n\":2}\n" || posts[1].hook != stopInput {
		t.Errorf("the first Stop posted lines %q and input %q, want the transcript so far and the hook's input", posts[1].lines, posts[1].hook)
	}
	if posts[2].lines != "{\"n\":3}\n" {
		t.Errorf("the second Stop posted %q, want only the line after the first post's", posts[2].lines)
	}
}

// A turn the API failed runs StopFailure and no Stop (#1280): it posts as
// Stop does, its input and the turn's new lines, and the next turn's Stop
// carries only the lines after them.
func TestHooksPostAFailedTurnAsStopDoes(t *testing.T) {
	inbox := &hookInbox{}
	hub := httptest.NewServer(inbox)
	defer hub.Close()
	dir := setUpTestVM(t, hub.URL+"/mcp")
	transcript := filepath.Join(t.TempDir(), "session.jsonl")
	failureInput := `{"hook_event_name":"StopFailure","transcript_path":"` + transcript + `","error":"rate_limit"}`
	if err := os.WriteFile(transcript, []byte("{\"n\":1}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	runHook(t, dir, HookStopFailure, failureInput, "session_01synthetic")
	appendLines(t, transcript, "{\"n\":2}\n")
	runHook(t, dir, HookStop, `{"hook_event_name":"Stop","transcript_path":"`+transcript+`"}`, "session_01synthetic")

	posts := inbox.taken()
	if len(posts) != 2 || posts[0].hook != failureInput || posts[0].lines != "{\"n\":1}\n" || posts[1].lines != "{\"n\":2}\n" {
		t.Fatalf("the hub got %+v, want the failed turn's input and line, then the next turn's line alone", posts)
	}
}

func TestHooksStopSendsAgainWhatTheHubRefused(t *testing.T) {
	inbox := &hookInbox{answers: []int{http.StatusBadRequest}}
	hub := httptest.NewServer(inbox)
	defer hub.Close()
	dir := setUpTestVM(t, hub.URL+"/mcp")
	transcript := filepath.Join(t.TempDir(), "session.jsonl")
	stopInput := `{"hook_event_name":"Stop","transcript_path":"` + transcript + `"}`
	if err := os.WriteFile(transcript, []byte("{\"n\":1}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	runHook(t, dir, HookStop, stopInput, "session_01synthetic")
	appendLines(t, transcript, "{\"n\":2}\n")
	runHook(t, dir, HookStop, stopInput, "session_01synthetic")

	posts := inbox.taken()
	if len(posts) != 2 || posts[1].lines != "{\"n\":1}\n{\"n\":2}\n" {
		t.Errorf("after a refused post the hub got %+v, want the refusal not tried again and the next Stop to carry both turns' lines", posts)
	}
}

func TestHooksTryALostPostAgain(t *testing.T) {
	t.Parallel() // curl waits a second before each retry
	inbox := &hookInbox{answers: []int{http.StatusServiceUnavailable, http.StatusServiceUnavailable}}
	hub := httptest.NewServer(inbox)
	defer hub.Close()
	dir := setUpTestVM(t, hub.URL+"/mcp")
	transcript := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(transcript, []byte("{\"n\":1}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	runHook(t, dir, HookSessionStart, `{"hook_event_name":"SessionStart","source":"startup"}`, "session_01synthetic")
	runHook(t, dir, HookStop, `{"hook_event_name":"Stop","transcript_path":"`+transcript+`"}`, "session_01synthetic")

	posts := inbox.taken()
	if len(posts) != 4 || posts[2].session != "session_01synthetic" || posts[3].lines != "{\"n\":1}\n" {
		t.Fatalf("the hub got %+v, want each hook's post tried again after a 503", posts)
	}
	if sent, err := os.ReadFile(transcript + ".rulo-sent"); err != nil || string(sent) != "1\n" {
		t.Errorf("after the retried Stop landed the script recorded %q (%v), want 1", sent, err)
	}
}

func TestHooksDoNothingWithNoRemoteSession(t *testing.T) {
	inbox := &hookInbox{}
	hub := httptest.NewServer(inbox)
	defer hub.Close()
	dir := setUpTestVM(t, hub.URL+"/mcp")

	out, errOut := runHook(t, dir, HookSessionStart, `{"hook_event_name":"SessionStart","source":"startup"}`, "")
	runHook(t, dir, HookStop, `{"hook_event_name":"Stop","transcript_path":"/dev/null"}`, "")
	if posts := inbox.taken(); len(posts) != 0 || out != "" || errOut != "" {
		t.Errorf("with no remote session the hooks posted %+v and printed %q, %q; want nothing", posts, out, errOut)
	}
}

func TestHooksStayQuietWhenTheHubIsUnreachable(t *testing.T) {
	t.Parallel() // curl backs off for 15s before it gives up
	hub := httptest.NewServer(http.NotFoundHandler())
	dir := setUpTestVM(t, hub.URL+"/mcp")
	hub.Close()

	out, errOut := runHook(t, dir, HookSessionStart, `{"hook_event_name":"SessionStart","source":"startup"}`, "session_01synthetic")
	if out != "" || errOut != "" {
		t.Errorf("SessionStart printed %q and %q with the hub down, want nothing", out, errOut)
	}
}

func appendLines(t *testing.T, path, lines string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.WriteString(lines); err != nil {
		t.Fatal(err)
	}
}

// The SessionStart answer's first line is the connections, which the hook
// appends to the env file, and the rest is the hook's output, the prompt
// as context, which it prints. An answer with no connections, as after a
// compaction, leaves the env file as it is.
func TestHooksTakeTheSessionStartAnswer(t *testing.T) {
	answer, err := sessionStartAnswer([]byte("export GH_TOKEN='synthetic'\n"), "You are cirrus.\nAttach example-org/tools.")
	if err != nil {
		t.Fatal(err)
	}
	inbox := &hookInbox{started: answer}
	hub := httptest.NewServer(inbox)
	defer hub.Close()
	home := setUpTestVM(t, hub.URL+"/mcp")

	out, errOut := runHook(t, home, HookSessionStart, `{"hook_event_name":"SessionStart","source":"startup"}`, "cse_01synthetic")
	var output struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &output); err != nil || errOut != "" {
		t.Fatalf("SessionStart printed %q and %q (%v), want the hook's output alone", out, errOut, err)
	}
	if output.HookSpecificOutput.HookEventName != HookSessionStart || output.HookSpecificOutput.AdditionalContext != "You are cirrus.\nAttach example-org/tools." {
		t.Errorf("the hook's output is %+v, want the prompt as SessionStart's context", output)
	}
	env, _ := os.ReadFile(filepath.Join(home, "claude-env"))
	if string(env) != "export GH_TOKEN='synthetic'\n" {
		t.Errorf("the env file holds %q, want the connections", env)
	}

	if inbox.started, err = sessionStartAnswer(nil, "You are cirrus."); err != nil {
		t.Fatal(err)
	}
	out, _ = runHook(t, home, HookSessionStart, `{"hook_event_name":"SessionStart","source":"compact"}`, "cse_01synthetic")
	if !strings.Contains(out, `"additionalContext":"You are cirrus."`) {
		t.Errorf("after a compaction the hook printed %q, want the prompt again", out)
	}
	if again, _ := os.ReadFile(filepath.Join(home, "claude-env")); string(again) != string(env) {
		t.Errorf("an answer with no connections changed the env file to %q", again)
	}
}

// guard runs the add_repo guard the setup wrote in home, as the CLI runs
// a PreToolUse hook, and returns its exit code and stderr, which the
// model reads when the code is 2.
func guard(t *testing.T, home, input, remoteSession string) (code int, stderr string) {
	t.Helper()
	cmd := exec.Command("sh", filepath.Join(home, hookFile), HookPreToolUse)
	cmd.Dir = home
	cmd.Env = append(os.Environ(), "HOME="+home, "CLAUDE_CODE_REMOTE_SESSION_ID="+remoteSession)
	cmd.Stdin = strings.NewReader(input)
	var errOut strings.Builder
	cmd.Stderr = &errOut
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode(), errOut.String()
}

const addRepoInput = `{"hook_event_name":"PreToolUse","tool_name":"mcp__claude-code-remote__add_repo","tool_input":{"owner":"example-org","repo":"second","access":"push"}}`

// The setup has the session deny the claude-code-remote tools that act on
// the account, and guard add_repo (ADR-0061).
func TestSetupScriptDeniesTheAccountsToolsAndGuardsAddRepo(t *testing.T) {
	home := setUpTestVM(t, "https://hub.example.test/mcp")
	var settings struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Command string `json:"command"`
				Timeout int    `json:"timeout"`
			} `json:"hooks"`
		} `json:"hooks"`
		Permissions struct {
			Deny []string `json:"deny"`
		} `json:"permissions"`
	}
	raw, _ := os.ReadFile(filepath.Join(home, ".claude", "settings.json"))
	if err := json.Unmarshal(raw, &settings); err != nil {
		t.Fatalf("~/.claude/settings.json: %v: %s", err, raw)
	}
	guards := settings.Hooks[HookPreToolUse]
	if len(guards) != 2 || guards[0].Matcher != "mcp__claude-code-remote__add_repo" ||
		!strings.Contains(guards[0].Hooks[0].Command, hookFile+`" PreToolUse`) {
		t.Errorf("the PreToolUse hooks are %+v, want the guard on add_repo first", guards)
	}
	// and send_message's, which posts the file a call attaches, with time
	// for 20 MB (ADR-0073)
	if len(guards) == 2 && (guards[1].Matcher != "mcp__rulo__send_message" ||
		!strings.HasSuffix(guards[1].Hooks[0].Command, hookFile+`" attach`) || guards[1].Hooks[0].Timeout != 180) {
		t.Errorf("the second PreToolUse hook is %+v, want send_message's, with a 180 s timeout", guards[1])
	}
	denied := strings.Join(settings.Permissions.Deny, " ")
	for _, tool := range []string{"list_sessions", "get_session", "list_events", "list_triggers", "list_environments",
		"send_later", "send_message", "create_session", "archive_session", "create_trigger", "fire_trigger",
		"update_trigger", "delete_trigger", "check_repo_access",
		"confirm_repository_trust", "create_environment", "get_environment", "get_event", "get_trigger",
		"interrupt_session", "list_computer_folders", "read_documentation", "request_computer_folder",
		"request_credential", "set_session_tags", "set_session_title", "subscribe_pr_activity",
		"switch_environment", "unarchive_session", "unsubscribe_pr_activity", "unwatch_url",
		"update_environment", "watch_url"} {
		if !slices.Contains(settings.Permissions.Deny, "mcp__claude-code-remote__"+tool) {
			t.Errorf("%s isn't denied: %s", tool, denied)
		}
	}
	for _, tool := range []string{"add_repo", "register_repo_root", "list_repos"} {
		if strings.Contains(denied, "__"+tool) {
			t.Errorf("%s, which attaching the loop's repos needs, is denied", tool)
		}
	}
}

// The guard lets add_repo go ahead only on the hub's 204, and refuses it
// with exit 2 otherwise: on the hub's refusal, with the hub down, or with
// no session to name (ADR-0061).
func TestAddRepoGuardGoesAheadOnlyOnTheHubsWord(t *testing.T) {
	t.Parallel() // curl backs off before it gives up on a hub that's down
	inbox := &hookInbox{answers: []int{http.StatusNoContent, http.StatusConflict}}
	hub := httptest.NewServer(inbox)
	defer hub.Close()
	home := setUpTestVM(t, hub.URL+"/mcp")

	if code, errOut := guard(t, home, addRepoInput, "cse_01Synthetic"); code != 0 {
		t.Errorf("the hub took the repo, and the guard exited %d: %s", code, errOut)
	}
	posts := inbox.taken()
	if len(posts) != 1 || posts[0].hook != addRepoInput || posts[0].session != "cse_01Synthetic" {
		t.Errorf("the guard posted %+v, want the call's input and the session", posts)
	}
	if code, errOut := guard(t, home, addRepoInput, "cse_01Synthetic"); code != 2 || !strings.Contains(errOut, "Rulo refused this add_repo") {
		t.Errorf("the hub refused the repo, and the guard exited %d: %q, want 2 with the refusal", code, errOut)
	}
	if code, _ := guard(t, home, addRepoInput, ""); code != 2 {
		t.Errorf("with no session to name the guard exited %d, want 2", code)
	}
	hub.Close()
	if code, errOut := guard(t, home, addRepoInput, "cse_01Synthetic"); code != 2 || !strings.Contains(errOut, "can't be reached") {
		t.Errorf("with the hub down the guard exited %d: %q, want 2 saying so", code, errOut)
	}
}

// The setup script carries its own digest: the SHA-256 of its text with
// the digest's place blank. It is the same for the same text, so a hub
// upgrade that leaves the script as it was flags no loop, and it differs
// for another script (#1381).
func TestSetupScriptCarriesItsOwnDigest(t *testing.T) {
	script, err := SetupScript("https://hub.example.test/mcp")
	if err != nil {
		t.Fatal(err)
	}
	digest, err := ScriptDigest("https://hub.example.test/mcp")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(script, digest) != 1 || strings.Contains(script, scriptDigestBlank) {
		t.Fatalf("the script carries its digest %d times, or still its blank", strings.Count(script, digest))
	}
	if blanked := strings.Replace(script, digest, scriptDigestBlank, 1); templateDigest(blanked) != digest {
		t.Error("the digest isn't the SHA-256 of the script with its place blank")
	}
	again, _ := SetupScript("https://hub.example.test/mcp")
	if again != script {
		t.Error("the same hub's script differs between two calls")
	}
	if other, _ := ScriptDigest("https://other.example.test/mcp"); other == digest {
		t.Error("another hub's script has the same digest")
	}
}
