//go:build integration

package itest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The API is not open because it is on localhost (#239). This is the running
// binary, not a handler in a test: what another process on the machine, or a
// page in the operator's browser, actually gets back.
func TestAPIRefusesWhatIsNotTheOperator(t *testing.T) {
	t.Parallel()
	s := startServer(t, t.TempDir())
	s.createLoop("guarded", nil)

	// A local process with no credential — the case the old API answered.
	resp, body := s.raw("GET", "/api/loops", nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("GET /api/loops with no token = %d, want 401 (%s)", resp.StatusCode, body)
	}
	if bytes.Contains(body, []byte("guarded")) {
		t.Error("a refused request was answered with the fleet anyway")
	}

	// A page on another site, posting a JSON body with a content type that
	// needs no preflight — with the session cookie attached, as a browser
	// would attach it.
	resp, _ = s.raw("POST", "/api/loops", strings.NewReader(`{"name":"evil"}`), map[string]string{
		"Content-Type": "text/plain;charset=UTF-8",
		"Origin":       "http://attacker.example",
		"Cookie":       "rulo_operator=" + s.operatorToken,
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-origin POST /api/loops = %d, want 403", resp.StatusCode)
	}

	// DNS rebinding: the request reaches the socket, and names a host this
	// hub does not answer to.
	resp, _ = s.raw("GET", "/api/loops", nil, map[string]string{
		"Host":          "spool.attacker.example",
		"Authorization": "Bearer " + s.operatorToken,
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("GET /api/loops with a foreign Host = %d, want 403", resp.StatusCode)
	}

	// The credential a loop actually holds, presented where the operator's
	// belongs. ADR-0030 calls two credentials that cannot be confused for one
	// another the point of the design; this is the test that a refactor
	// unifying the two checks would fail.
	resp, _ = s.raw("GET", "/api/loops", nil, map[string]string{
		"Authorization": "Bearer " + hubMCPToken(t, s, "guarded"),
	})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("a loop's own MCP token at /api/loops = %d, want 401", resp.StatusCode)
	}

	// And the fleet is still there for the operator, who has the token.
	var loops []loopView
	s.mustJSON("GET", "/api/loops", nil, &loops)
	if len(loops) != 1 || loops[0].Name != "guarded" {
		t.Fatalf("the operator's own request must still work, got %+v", loops)
	}
}

// The control room's path: trade the token for a cookie once, then hold only
// the cookie — which is what an EventSource stream can carry and a header is
// not. Proved end to end against the running hub, because the cookie's
// attributes only mean anything to a real client.
func TestOperatorCookieLogin(t *testing.T) {
	t.Parallel()
	s := startServer(t, t.TempDir())
	s.createLoop("cookied", nil)

	resp, body := s.raw("POST", "/api/login", strings.NewReader(`{"token":"wrong"}`),
		map[string]string{"Content-Type": "application/json"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("login with a wrong token = %d, want 401 (%s)", resp.StatusCode, body)
	}

	resp, body = s.raw("POST", "/api/login",
		strings.NewReader(`{"token":"`+s.operatorToken+`"}`),
		map[string]string{"Content-Type": "application/json"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login = %d, want 200 (%s)", resp.StatusCode, body)
	}
	var session *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == "rulo_operator" {
			session = c
		}
	}
	if session == nil {
		t.Fatal("login set no session cookie")
	}
	if !session.HttpOnly || session.SameSite != http.SameSiteStrictMode {
		t.Errorf("session cookie = %+v, want HttpOnly and SameSite=Strict", session)
	}

	// The cookie alone, no Authorization header: the control room's requests.
	resp, body = s.raw("GET", "/api/loops", nil, map[string]string{
		"Cookie": session.Name + "=" + session.Value,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/loops with the session cookie = %d, want 200 (%s)", resp.StatusCode, body)
	}
	var loops []loopView
	if err := json.Unmarshal(body, &loops); err != nil || len(loops) != 1 {
		t.Fatalf("cookie request returned %s (%v)", body, err)
	}

	// Logging out ends it: the cookie names a session, not the token, and
	// signing out ends the session as well as clearing the browser's copy
	// (ADR-0048), so the same value is refused afterwards.
	if session.Value == s.operatorToken {
		t.Fatal("the session cookie holds the token itself; want a session ID")
	}
	resp, _ = s.raw("POST", "/api/logout", nil, map[string]string{"Cookie": session.Name + "=" + session.Value})
	if resp.StatusCode != http.StatusNoContent {
		t.Errorf("logout = %d, want 204", resp.StatusCode)
	}
	cleared := false
	for _, c := range resp.Cookies() {
		if c.Name == "rulo_operator" && c.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Error("logout must expire the session cookie")
	}
	if resp, _ = s.raw("GET", "/api/loops", nil, map[string]string{"Cookie": session.Name + "=" + session.Value}); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("the cookie after logout = %d, want 401: the session ended", resp.StatusCode)
	}
}

// A session the operator token opened ends when the token does: replacing
// the token, by removing its file and restarting (ADR-0030), refuses the
// cookie as it refused the token-valued cookie before sessions had rows
// (ADR-0048).
func TestATokenSessionEndsWithTheToken(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	s := startServer(t, dataDir)
	resp, body := s.raw("POST", "/api/login", strings.NewReader(`{"token":"`+s.operatorToken+`"}`),
		map[string]string{"Content-Type": "application/json"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login = %d, want 200 (%s)", resp.StatusCode, body)
	}
	var cookie string
	for _, c := range resp.Cookies() {
		if c.Name == "rulo_operator" {
			cookie = c.Name + "=" + c.Value
		}
	}
	if resp, body := s.raw("GET", "/api/loops", nil, map[string]string{"Cookie": cookie}); resp.StatusCode != http.StatusOK {
		t.Fatalf("the token session before the token changed = %d, want 200 (%s)", resp.StatusCode, body)
	}
	s.stop()

	if err := os.Remove(filepath.Join(dataDir, "operator-token")); err != nil {
		t.Fatal(err)
	}
	s2 := startServer(t, dataDir)
	if s2.operatorToken == s.operatorToken {
		t.Fatal("the restart kept the old token; want a new one")
	}
	if resp, body := s2.raw("GET", "/api/loops", nil, map[string]string{"Cookie": cookie}); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("the token session after the token changed = %d, want 401 (%s)", resp.StatusCode, body)
	}
}

// A method a route does not take is 405 with Allow, and a path no route has
// is 404, both as JSON (#245). Tier 2 runs a binary with no control room
// embedded, so this proves the answer on that build; the build that embeds
// one is proved at tier 1 (TestAPIRefusalsAreNeverTheUI).
func TestAPIMethodAndPathRefusals(t *testing.T) {
	t.Parallel()
	s := startServer(t, t.TempDir())
	resp, body := s.do("DELETE", "/api/settings", nil)
	if resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Allow") != "GET, PUT" {
		t.Fatalf("DELETE /api/settings = %d, Allow %q: %s; want 405, Allow GET, PUT",
			resp.StatusCode, resp.Header.Get("Allow"), body)
	}
	resp, body = s.do("GET", "/api/no-such-route", nil)
	if resp.StatusCode != http.StatusNotFound || !json.Valid(body) {
		t.Fatalf("GET /api/no-such-route = %d %s, want a JSON 404", resp.StatusCode, body)
	}
}

// Health answers anyone who can reach the port, so it says the hub is up and
// nothing about the host (#258): not the runtime its loops get, which tells a
// scanner whether they run uncontained, and not the claude CLI it found.
func TestHealthSaysOnlyThatTheHubIsUp(t *testing.T) {
	t.Parallel()
	s := startServer(t, t.TempDir())

	resp, body := s.raw("GET", "/api/health", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/health without a credential = %d, want 200 (%s)", resp.StatusCode, body)
	}
	var fields map[string]any
	if err := json.Unmarshal(body, &fields); err != nil {
		t.Fatalf("decode health: %v (%s)", err, body)
	}
	if len(fields) != 1 || fields["ok"] != true {
		t.Errorf("health = %s, want exactly {\"ok\":true}", body)
	}
}

// A browser signed in before the rename holds spool_operator. After the
// upgrade, a restart onto the new build, it is still signed in, and the
// hub moves its session to rulo_operator and drops the old cookie
// (ADR-0074).
func TestACookieFromBeforeTheRenameStaysSignedIn(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	hub := startServer(t, dataDir)
	resp, body := hub.raw("POST", "/api/login", strings.NewReader(`{"token":"`+hub.operatorToken+`"}`),
		map[string]string{"Content-Type": "application/json"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login = %d, want 200 (%s)", resp.StatusCode, body)
	}
	var session string
	for _, cookie := range resp.Cookies() {
		if cookie.Name == "rulo_operator" {
			session = cookie.Value
		}
	}
	if session == "" {
		t.Fatal("login set no rulo_operator cookie")
	}
	hub.stop()

	hub = startServer(t, dataDir)
	resp, body = hub.raw("GET", "/api/loops", nil, map[string]string{"Cookie": "spool_operator=" + session})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the old cookie after the upgrade = %d, want 200 (%s)", resp.StatusCode, body)
	}
	moved, dropped := false, false
	for _, cookie := range resp.Cookies() {
		moved = moved || (cookie.Name == "rulo_operator" && cookie.Value == session && cookie.MaxAge > 0)
		dropped = dropped || (cookie.Name == "spool_operator" && cookie.MaxAge < 0)
	}
	if !moved || !dropped {
		t.Fatalf("the response set %v; want the session moved to rulo_operator and spool_operator dropped", resp.Cookies())
	}
}
