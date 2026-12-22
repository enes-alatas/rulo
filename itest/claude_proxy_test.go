//go:build integration

package itest

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/enes-alatas/rulo/internal/datadir"
	"github.com/enes-alatas/rulo/internal/store"
	"github.com/enes-alatas/rulo/internal/store/sqlite"
)

// startProxyHub starts a bare hub with one loop, its Claude login signed in
// on the synthetic token and Anthropic's API a stand-in that admits that
// token alone.
func startProxyHub(t *testing.T, name string) (*server, *anthropicFake) {
	t.Helper()
	fake := newAnthropicFake(t, cloudFixtureToken)
	dataDir := t.TempDir()
	s := startServerArgs(t, dataDir, "--runtime", "bare")
	s.createLoop(name, nil)
	s.stop()
	storeCloudAccount(t, dataDir, store.CloudAccount{
		Token:        cloudFixtureToken,
		RefreshToken: "sk-ant-ort01-fixture-cloud-refresh",
		ExpiresAt:    time.Now().Add(8 * time.Hour).UnixMilli(),
		OrgUUID:      "00000000-0000-4000-8000-000000000001",
	})
	return startServerArgs(t, dataDir, "--runtime", "bare", "--cloud-api-base", fake.URL), fake
}

// postModel sends a model request to the Claude proxy as claude does,
// logged in with token, and returns the status.
func postModel(t *testing.T, s *server, method, path, token string) int {
	t.Helper()
	req, err := http.NewRequest(method, s.mcpURL+path, bytes.NewBufferString(`{"model":"claude-haiku-fixture","max_tokens":1,"messages":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("X-Api-Key", "sk-ant-api03-fixture-not-forwarded")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// The Claude proxy on the loop listener forwards a loop's model request to
// Anthropic's API with the hub's Claude token in place of the loop's own
// hub token, which is the only credential it admits. It forwards model
// requests alone: the sessions API, which the same token drives, is
// refused, and nothing else of the request's credentials crosses
// (ADR-0058).
func TestTheClaudeProxyForwardsModelRequestsOnTheHubsToken(t *testing.T) {
	t.Parallel()
	s, fake := startProxyHub(t, "aster")
	token := hubMCPToken(t, s, "aster")

	if got := postModel(t, s, "POST", "/claude/v1/messages?beta=true", token); got != http.StatusOK {
		t.Fatalf("a loop's model request answered %d, want 200 from the stand-in on the hub's token", got)
	}
	fake.Mu.Lock()
	messages := append([]apiMessage(nil), fake.Messages...)
	fake.Mu.Unlock()
	if len(messages) != 1 {
		t.Fatalf("the stand-in took %d model requests, want 1", len(messages))
	}
	if got := messages[0].Headers.Get("Authorization"); got != "Bearer "+cloudFixtureToken {
		t.Errorf("forwarded Authorization = %q, want the hub's Claude token", got)
	}
	if got := messages[0].Headers.Get("X-Api-Key"); got != "" {
		t.Errorf("the loop's own x-api-key crossed: %q", got)
	}
	if messages[0].Query != "beta=true" || messages[0].Body["model"] != "claude-haiku-fixture" {
		t.Errorf("forwarded query %q and body %v, want the loop's own", messages[0].Query, messages[0].Body)
	}

	for _, refused := range []struct {
		method, path, token string
		want                int
	}{
		{"POST", "/claude/v1/messages", "", http.StatusUnauthorized},
		{"POST", "/claude/v1/messages", "not-a-loop-token", http.StatusUnauthorized},
		{"POST", "/claude/v1/messages", cloudFixtureToken, http.StatusUnauthorized},
		{"GET", "/claude/v1/messages", token, http.StatusNotFound},
		{"POST", "/claude/v1/sessions", token, http.StatusNotFound},
		{"GET", "/claude/v1/environment_providers", token, http.StatusNotFound},
		// the hub's mux redirects an unclean path to its clean one, which
		// the client follows as POST /v1/sessions: the proxy refuses that,
		// and logs nothing new, having logged it a row above
		{"POST", "/claude/v1/messages/../sessions", token, http.StatusNotFound},
		// the Batches API, which a prefix rule for the CLI's paths under
		// /v1/messages/ would open (#1997)
		{"POST", "/claude/v1/messages/batches", token, http.StatusNotFound},
		{"GET", "/claude/v1/messages/batches", token, http.StatusNotFound},
		// a repeat, which the proxy refuses and does not log again
		{"POST", "/claude/v1/sessions", token, http.StatusNotFound},
	} {
		if got := postModel(t, s, refused.method, refused.path, refused.token); got != refused.want {
			t.Errorf("%s %s with token %q answered %d, want %d", refused.method, refused.path, refused.token, got, refused.want)
		}
	}
	fake.Mu.Lock()
	reached := len(fake.Messages)
	fake.Mu.Unlock()
	if reached != 1 {
		t.Errorf("a refused request reached the stand-in: %d model requests", reached)
	}
	// a refusal is logged, method and path, once a path: the first is the
	// measurement of a path a new CLI sends (#1997)
	const refusedLog = "Claude proxy: refused a request it does not forward"
	for _, want := range []string{"method=POST path=/v1/messages/batches", "method=GET path=/v1/messages/batches"} {
		if !s.logged(want) {
			t.Errorf("the hub's log lacks the refusal %q", want)
		}
	}
	if got := strings.Count(s.log(), "loop=aster method=POST path=/v1/sessions"); got != 1 {
		t.Errorf("a path refused twice was logged %d times, want once:\n%s", got, s.log())
	}
	// GET /v1/messages, POST /v1/sessions, GET /v1/environment_providers,
	// and POST and GET /v1/messages/batches; the bad tokens' rows are
	// refused before the proxy knows a loop, and log nothing
	if got := strings.Count(s.log(), refusedLog); got != 5 {
		t.Errorf("logged %d refusals, want one for each of the 5 methods and paths the proxy refused with a loop's token", got)
	}
}

// With no Claude login and no setup-token the proxy refuses a model request
// the way Anthropic's API refuses a bad login, which claude reports as a
// refused login.
func TestTheClaudeProxyRefusesWithNoLogin(t *testing.T) {
	t.Parallel()
	s, fake := startProxyHub(t, "cosmos")
	s.signOutCloudAccount()
	if got := postModel(t, s, "POST", "/claude/v1/messages", hubMCPToken(t, s, "cosmos")); got != http.StatusUnauthorized {
		t.Fatalf("with no login a model request answered %d, want 401", got)
	}
	fake.Mu.Lock()
	defer fake.Mu.Unlock()
	if len(fake.Messages) != 0 {
		t.Fatal("a model request reached the API with no login")
	}
}

// dockerLoopReachesTheModelThroughTheClaudeProxy: a contained loop holds no
// Claude credential. Its claude gets the Claude proxy as its base URL and
// its own hub token as its login, and is told to make no call past the
// proxy. Its model request reaches Anthropic's API through the hub on the
// hub's Claude token (ADR-0058).
func dockerLoopReachesTheModelThroughTheClaudeProxy(t *testing.T) {
	fake := newAnthropicFake(t, dockerTestToken)
	s := startDockerServer(t, t.TempDir(), "--cloud-api-base", fake.URL)
	s.createLoop("wsproxy", nil)
	cleanupWorkstation(t, s.loop("wsproxy").ID)

	// one probe per script: fakeclaude answers a session's turn N with line
	// N, and the creation tick may already have taken turn 1, so a single
	// line, which repeats, is the only one every turn reads. A script set
	// again rotates the session, and a loop already asleep spawns afresh for
	// the handoff turn, which then runs the new script too (#995). So each
	// probe reads only the turn its own message started, and the model
	// requests made from then on.
	var requestsBefore int
	probe := func(directive, ask, prefix string) turn {
		s.scriptLoop("wsproxy", directive+"\n")
		seen := map[string]bool{}
		for _, done := range s.completed("wsproxy") {
			seen[done.ID] = true
		}
		fake.Mu.Lock()
		requestsBefore = len(fake.Messages)
		fake.Mu.Unlock()
		s.message("wsproxy", ask)
		return s.waitTurn("wsproxy", 90*time.Second, func(tr turn) bool {
			return !seen[tr.ID] && tr.Trigger == "message" && strings.HasPrefix(tr.ResultText, prefix)
		})
	}
	login := probe("!env64 CLAUDE_CODE_OAUTH_TOKEN", "which login?", "CLAUDE_CODE_OAUTH_TOKEN=")
	base := probe("!env ANTHROPIC_BASE_URL", "where?", "ANTHROPIC_BASE_URL=")
	quiet := probe("!env CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "anything past the proxy?", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=")
	// asleep, so the rotation's handoff turn spawns on the new script and
	// asks the model too, on every run rather than when the timing falls
	// that way (#995): the ask is counted apart from it
	s.waitState("wsproxy", "asleep", 30*time.Second)
	asked := probe("!model", "ask the model", "model:")

	// the redactor names what it matched: the loop's hub token, never the
	// hub's Claude token
	if login.ResultText != "CLAUDE_CODE_OAUTH_TOKEN=<redacted:hub_mcp_token>" {
		t.Errorf("the contained loop's login = %q, want its own hub token", login.ResultText)
	}
	if !strings.HasSuffix(base.ResultText, ":"+s.port(s.mcpURL)+"/claude") {
		t.Errorf("the contained loop's base URL = %q, want the Claude proxy on the loop listener", base.ResultText)
	}
	// claude's direct calls to api.anthropic.com would carry the hub token
	if quiet.ResultText != "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1" {
		t.Errorf("the contained loop's claude is not kept to the proxy: %q", quiet.ResultText)
	}
	if asked.ResultText != "model: 200" {
		t.Fatalf("the contained loop's model request answered %q, want 200 through the proxy", asked.ResultText)
	}
	fake.Mu.Lock()
	defer fake.Mu.Unlock()
	asks := fake.Messages[requestsBefore:]
	if len(asks) != 1 {
		t.Fatalf("the stand-in took %d model requests for the ask, want 1", len(asks))
	}
	for _, request := range fake.Messages {
		if request.Headers.Get("Authorization") != "Bearer "+dockerTestToken {
			t.Fatal("a model request reached the stand-in on a token other than the hub's")
		}
	}
}

// storeCloudAccount stores account as the default Claude login's sign-in,
// with the hub stopped.
func storeCloudAccount(t *testing.T, dataDir string, account store.CloudAccount) {
	t.Helper()
	db, err := sqlite.Open(datadir.DBPath(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	putDefaultLogin(t, db, account)
}

// putDefaultLogin stores account as the default Claude login's sign-in in
// db, adding the login if it holds none.
func putDefaultLogin(t *testing.T, db store.Store, account store.CloudAccount) {
	t.Helper()
	ctx := context.Background()
	err := db.ClaudeLogins().SetAccount(ctx, store.DefaultClaudeLogin, account)
	if errors.Is(err, store.ErrNotFound) {
		err = db.ClaudeLogins().Create(ctx, &store.ClaudeLogin{Name: store.DefaultClaudeLogin, Account: account, CreatedAt: 1})
	}
	if err != nil {
		t.Fatal(err)
	}
}
