//go:build integration

package itest

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// agentRedirect is where the test agent registers its approvals to go.
const agentRedirect = "https://agent.example.test/callback"

// signInHub is a hub with agent sign-in switched on by an admin, ada, and
// its cloud listener at a cloud address, so both listeners serve sign-in.
type signInHub struct {
	*server
	admin, member string
}

func startSignInHub(t *testing.T) signInHub {
	t.Helper()
	hub := startServerArgs(t, t.TempDir(), "--runtime", "bare", "--cloud-listen", "127.0.0.1:0", "--cloud-loopback-address")
	signIn := signInHub{server: hub, member: hub.signedInAs("mia", "member"), admin: hub.signedInAs("ada", "admin")}
	if resp, body := hub.do("PUT", "/api/settings/cloud/address", map[string]string{"address": hub.cloudURL}); resp.StatusCode != http.StatusOK {
		t.Fatalf("set the cloud address: %d %s", resp.StatusCode, body)
	}
	signIn.switchSignIn(true)
	return signIn
}

func (hub signInHub) switchSignIn(on bool) {
	hub.t.Helper()
	body := map[string]any{"on": on, "address": hub.baseURL}
	if resp, got := hub.asCookie("PUT", "/api/settings/manage-signin", hub.admin, body); resp.StatusCode != http.StatusOK {
		hub.t.Fatalf("switch agent sign-in on=%v: %d %s", on, resp.StatusCode, got)
	}
}

// postJSON posts body as JSON to rawURL with no credential, as an agent
// does, and returns the status and the decoded answer.
func postJSON(t *testing.T, rawURL string, body any) (int, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	resp, err := http.Post(rawURL, "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	return decodeAnswer(t, resp)
}

// postForm posts form to rawURL, as an agent exchanges a code.
func postForm(t *testing.T, rawURL string, form url.Values) (int, map[string]any) {
	t.Helper()
	resp, err := http.PostForm(rawURL, form)
	if err != nil {
		t.Fatal(err)
	}
	return decodeAnswer(t, resp)
}

func decodeAnswer(t *testing.T, resp *http.Response) (int, map[string]any) {
	t.Helper()
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	answer := map[string]any{}
	_ = json.Unmarshal(raw, &answer)
	return resp.StatusCode, answer
}

// register registers the test agent on issuer and returns its client_id.
func register(t *testing.T, issuer, name string) string {
	t.Helper()
	status, answer := postJSON(t, issuer+"/oauth/register", map[string]any{
		"client_name": name, "redirect_uris": []string{agentRedirect},
		"grant_types": []string{"authorization_code", "refresh_token"}, "token_endpoint_auth_method": "none",
	})
	clientID, _ := answer["client_id"].(string)
	if status != http.StatusCreated || clientID == "" {
		t.Fatalf("register on %s: %d %v", issuer, status, answer)
	}
	return clientID
}

// pkce is a fresh PKCE verifier and its S256 challenge.
func pkce() (verifier, challenge string) {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	verifier = base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

// authorizationRequest is what an agent sends the browser to the approval
// page with.
func authorizationRequest(clientID, challenge, issuer string) map[string]any {
	return map[string]any{
		"client_id": clientID, "redirect_uri": agentRedirect, "response_type": "code", "state": "st-123",
		"code_challenge": challenge, "code_challenge_method": "S256", "resource": issuer + "/manage/mcp",
		"scope": "read run credentials",
	}
}

// approve has session approve request with a token named name and scopes,
// and returns the redirect it answers.
func (hub signInHub) approve(session string, request map[string]any, name string, scopes ...string) *url.URL {
	hub.t.Helper()
	body := map[string]any{"approve": true, "name": name, "scopes": scopes}
	for key, value := range request {
		body[key] = value
	}
	resp, raw := hub.asCookie("POST", "/api/oauth/approval", session, body)
	if resp.StatusCode != http.StatusOK {
		hub.t.Fatalf("approve %s: %d %s", name, resp.StatusCode, raw)
	}
	var answer struct {
		Redirect string `json:"redirect"`
	}
	_ = json.Unmarshal(raw, &answer)
	redirect, err := url.Parse(answer.Redirect)
	if err != nil {
		hub.t.Fatal(err)
	}
	return redirect
}

// exchange trades code for a token on issuer.
func exchange(t *testing.T, issuer, clientID, code, verifier string) (int, map[string]any) {
	t.Helper()
	return postForm(t, issuer+"/oauth/token", url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "client_id": {clientID},
		"redirect_uri": {agentRedirect}, "code_verifier": {verifier},
	})
}

// An agent registers on either listener, an admin approves it in the
// control room with the scopes and name they choose, and the code the
// redirect carries is exchanged once, under PKCE, for an ordinary
// management token owned by the admin and marked as given by sign-in
// (ADR-0067). A code that comes back revokes the token it gave.
func TestAnAgentSignsInAndGetsAManagementToken(t *testing.T) {
	t.Parallel()
	hub := startSignInHub(t)
	hub.createLoop("gamma", nil)

	for _, issuer := range []string{hub.baseURL, hub.cloudURL} {
		clientID := register(t, issuer, "Chat Agent")
		verifier, challenge := pkce()
		request := authorizationRequest(clientID, challenge, issuer)

		resp, raw := hub.asCookie("POST", "/api/oauth/authorization", hub.admin, request)
		var shown struct {
			RedirectHost string   `json:"redirect_host"`
			AgentName    string   `json:"agent_name"`
			AskedScopes  []string `json:"asked_scopes"`
			TokenName    string   `json:"token_name"`
		}
		_ = json.Unmarshal(raw, &shown)
		// the first listener's token is revoked by the end of its round, so
		// the name is free again
		wantName := "chat-agent"
		if resp.StatusCode != http.StatusOK || shown.RedirectHost != "agent.example.test" || shown.AgentName != "Chat Agent" ||
			strings.Join(shown.AskedScopes, ",") != "read,run,credentials" || shown.TokenName != wantName {
			t.Fatalf("the approval page's request on %s: %d %s", issuer, resp.StatusCode, raw)
		}

		redirect := hub.approve(hub.admin, request, wantName, "read")
		query := redirect.Query()
		if redirect.Host != "agent.example.test" || query.Get("state") != "st-123" || query.Get("iss") != issuer || query.Get("code") == "" {
			t.Fatalf("the approval's redirect on %s: %s", issuer, redirect)
		}
		status, answer := exchange(t, issuer, clientID, query.Get("code"), verifier)
		token, _ := answer["access_token"].(string)
		expiresIn, _ := answer["expires_in"].(float64)
		if status != http.StatusOK || !strings.HasPrefix(token, "rulo_manage_") || answer["token_type"] != "Bearer" ||
			answer["scope"] != "read" || expiresIn < 89*24*3600 || expiresIn > 90*24*3600 {
			t.Fatalf("the exchange on %s: %d %v", issuer, status, answer)
		}

		agent := manageSession(t, issuer, token)
		if tools := manageTools(t, agent); tools != "get_loop,list_connections,list_loops,list_teams" {
			t.Errorf("a read token given by sign-in on %s opens %s", issuer, tools)
		}

		var listed []struct {
			Name   string   `json:"name"`
			Owner  string   `json:"owner"`
			Scopes []string `json:"scopes"`
			SignIn *struct {
				Agent        string `json:"agent"`
				RedirectHost string `json:"redirect_host"`
			} `json:"signin"`
		}
		hub.mustJSON("GET", "/api/management-tokens", nil, &listed)
		found := false
		for _, managementToken := range listed {
			if managementToken.Name == wantName {
				found = managementToken.Owner == "ada" && managementToken.SignIn != nil &&
					managementToken.SignIn.Agent == "Chat Agent" && managementToken.SignIn.RedirectHost == "agent.example.test"
			}
		}
		if !found {
			t.Fatalf("the token list after the exchange on %s: %+v", issuer, listed)
		}

		// the same code again: refused, and the token it gave is revoked
		if status, answer := exchange(t, issuer, clientID, query.Get("code"), verifier); status != http.StatusBadRequest || answer["error"] != "invalid_grant" {
			t.Fatalf("a code exchanged twice on %s: %d %v", issuer, status, answer)
		}
		if status := bearerStatus(t, issuer, token); status != http.StatusUnauthorized {
			t.Errorf("the token a reused code gave, on %s: %d, want 401", issuer, status)
		}
	}
}

// bearerStatus is what /manage/mcp on listener answers an initialize with
// token as its bearer.
func bearerStatus(t *testing.T, listener, token string) int {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, listener+"/manage/mcp", strings.NewReader(mcpInitialize))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// Every way a sign-in can go wrong is refused where item 8 says: bounds at
// registration, an error with no redirect at the approval, invalid_grant
// alike at the exchange, an admin's approval alone, and nothing while the
// switch is off, where a token already given keeps working (ADR-0067).
func TestASignInIsRefusedWhereItShouldBe(t *testing.T) {
	t.Parallel()
	hub := startSignInHub(t)

	for what, body := range map[string]map[string]any{
		"no redirect URI":           {"client_name": "a", "redirect_uris": []string{}},
		"six redirect URIs":         {"client_name": "a", "redirect_uris": slicesOf(agentRedirect, 6)},
		"a redirect with userinfo":  {"redirect_uris": []string{"https://agent.example.test@evil.example.test/cb"}},
		"a redirect with fragment":  {"redirect_uris": []string{agentRedirect + "#frag"}},
		"plain http off loopback":   {"redirect_uris": []string{"http://agent.example.test/cb"}},
		"a unicode host":            {"redirect_uris": []string{"https://аgent.example.test/cb"}},
		"a bidi override in a path": {"redirect_uris": []string{"https://agent.example.test/\u202ebc/cb"}},
		"a redirect over 512 bytes": {"redirect_uris": []string{agentRedirect + "?" + strings.Repeat("a", 512)}},
		"a name over 64 characters": {"client_name": strings.Repeat("n", 65), "redirect_uris": []string{agentRedirect}},
		"a control character":       {"client_name": "a\x07b", "redirect_uris": []string{agentRedirect}},
		"a bidi override":           {"client_name": "a\u202eb", "redirect_uris": []string{agentRedirect}},
		"a zero-width joiner":       {"client_name": "a\u200db", "redirect_uris": []string{agentRedirect}},
		"a client secret method":    {"redirect_uris": []string{agentRedirect}, "token_endpoint_auth_method": "client_secret_basic"},
	} {
		if status, answer := postJSON(t, hub.cloudURL+"/oauth/register", body); status != http.StatusBadRequest {
			t.Errorf("registering %s: %d %v, want 400", what, status, answer)
		}
	}
	if status, _ := postJSON(t, hub.baseURL+"/oauth/register", map[string]any{"redirect_uris": []string{"http://127.0.0.1:43123/callback"}}); status != http.StatusCreated {
		t.Errorf("a local agent's loopback redirect: %d, want 201", status)
	}

	clientID := register(t, hub.cloudURL, "Chat Agent")
	verifier, challenge := pkce()
	good := authorizationRequest(clientID, challenge, hub.cloudURL)
	with := func(key string, value any) map[string]any {
		changed := map[string]any{}
		for key, field := range good {
			changed[key] = field
		}
		if value == nil {
			delete(changed, key)
		} else {
			changed[key] = value
		}
		return changed
	}
	otherHub := register(t, hub.baseURL, "Chat Agent")
	for what, request := range map[string]map[string]any{
		"an unknown client_id":    with("client_id", "e30.AAAA"),
		"a forged client_id":      with("client_id", strings.Replace(clientID, ".", "x.", 1)),
		"an unlisted redirect":    with("redirect_uri", "https://agent.example.test/other"),
		"no challenge":            with("code_challenge", nil),
		"the plain method":        with("code_challenge_method", "plain"),
		"another resource":        with("resource", "https://other.example.test/manage/mcp"),
		"the other listener's":    with("resource", hub.baseURL+"/manage/mcp"),
		"a token response type":   with("response_type", "token"),
		"a client from elsewhere": with("client_id", otherHub),
	} {
		resp, raw := hub.asCookie("POST", "/api/oauth/approval", hub.admin, mergeApproval(request))
		if resp.StatusCode != http.StatusBadRequest || errorCode(raw) != "oauth_request_invalid" || strings.Contains(string(raw), "redirect\"") {
			t.Errorf("approving %s: %d %s, want 400 oauth_request_invalid and no redirect", what, resp.StatusCode, raw)
		}
	}
	if resp, raw := hub.asCookie("POST", "/api/oauth/approval", hub.admin, mergeApproval(with("resource", nil))); resp.StatusCode != http.StatusOK {
		t.Errorf("a request with no resource reads as the management MCP: %d %s", resp.StatusCode, raw)
	}
	if resp, _ := hub.asCookie("POST", "/api/oauth/approval", hub.member, mergeApproval(good)); resp.StatusCode != http.StatusForbidden {
		t.Errorf("a member approves: %d, want 403", resp.StatusCode)
	}
	if resp, _ := hub.asCookie("POST", "/api/oauth/approval", "", mergeApproval(good)); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("nobody approves: %d, want 401", resp.StatusCode)
	}

	denied := hub.denyRedirect(good)
	if denied.Query().Get("error") != "access_denied" || denied.Query().Get("code") != "" || denied.Query().Get("iss") != hub.cloudURL {
		t.Errorf("a denial's redirect: %s", denied)
	}

	// each bad exchange spends a fresh code and answers invalid_grant alike
	fresh := func(name string) string {
		return hub.approve(hub.admin, good, name, "read").Query().Get("code")
	}
	for what, form := range map[string]url.Values{
		"an unknown code":      {"code": {"not-a-code"}},
		"a wrong verifier":     {"code": {fresh("v1")}, "code_verifier": {strings.Repeat("x", 43)}},
		"a wrong redirect URI": {"code": {fresh("v2")}, "redirect_uri": {"https://agent.example.test/other"}},
		"another client_id":    {"code": {fresh("v3")}, "client_id": {otherHub}},
	} {
		full := url.Values{"grant_type": {"authorization_code"}, "client_id": {clientID}, "redirect_uri": {agentRedirect}, "code_verifier": {verifier}}
		for key, value := range form {
			full[key] = value
		}
		if status, answer := postForm(t, hub.cloudURL+"/oauth/token", full); status != http.StatusBadRequest || answer["error"] != "invalid_grant" {
			t.Errorf("exchanging %s: %d %v, want invalid_grant", what, status, answer)
		}
	}
	if status, answer := exchange(t, hub.baseURL, clientID, fresh("v4"), verifier); status != http.StatusBadRequest || answer["error"] != "invalid_grant" {
		t.Errorf("a cloud listener's code on the operator listener: %d %v, want invalid_grant", status, answer)
	}
	if status, answer := postForm(t, hub.cloudURL+"/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"x"}}); status != http.StatusBadRequest || answer["error"] != "unsupported_grant_type" {
		t.Errorf("a refresh grant: %d %v, want unsupported_grant_type", status, answer)
	}
	var tokens []struct{ Name string }
	hub.mustJSON("GET", "/api/management-tokens", nil, &tokens)
	if len(tokens) != 0 {
		t.Fatalf("refused exchanges minted %+v", tokens)
	}

	status, answer := exchange(t, hub.cloudURL, clientID, fresh("kept"), verifier)
	kept, _ := answer["access_token"].(string)
	if status != http.StatusOK || kept == "" {
		t.Fatalf("the good exchange: %d %v", status, answer)
	}
	pending := fresh("pending")
	hub.switchSignIn(false)
	if status, _ := postJSON(t, hub.cloudURL+"/oauth/register", map[string]any{"redirect_uris": []string{agentRedirect}}); status != http.StatusNotFound {
		t.Errorf("registering while sign-in is off: %d, want 404", status)
	}
	if status, _ := exchange(t, hub.cloudURL, clientID, pending, verifier); status != http.StatusNotFound {
		t.Errorf("exchanging while sign-in is off: %d, want 404", status)
	}
	if resp, raw := hub.asCookie("POST", "/api/oauth/approval", hub.admin, mergeApproval(good)); resp.StatusCode != http.StatusConflict || errorCode(raw) != "oauth_off" {
		t.Errorf("approving while sign-in is off: %d %s, want 409 oauth_off", resp.StatusCode, raw)
	}
	if status := bearerStatus(t, hub.cloudURL, kept); status != http.StatusOK {
		t.Errorf("a token given by sign-in, after the switch went off: %d, want 200", status)
	}

	// on again makes a new key, so a registration from before is unknown
	hub.switchSignIn(true)
	if resp, raw := hub.asCookie("POST", "/api/oauth/approval", hub.admin, mergeApproval(good)); resp.StatusCode != http.StatusBadRequest || errorCode(raw) != "oauth_request_invalid" {
		t.Errorf("a registration from before the switch went on again: %d %s, want 400", resp.StatusCode, raw)
	}
}

// denyRedirect is where denying request sends the browser.
func (hub signInHub) denyRedirect(request map[string]any) *url.URL {
	hub.t.Helper()
	body := map[string]any{"approve": false}
	for key, value := range request {
		body[key] = value
	}
	resp, raw := hub.asCookie("POST", "/api/oauth/approval", hub.admin, body)
	if resp.StatusCode != http.StatusOK {
		hub.t.Fatalf("deny: %d %s", resp.StatusCode, raw)
	}
	var answer struct {
		Redirect string `json:"redirect"`
	}
	_ = json.Unmarshal(raw, &answer)
	redirect, _ := url.Parse(answer.Redirect)
	return redirect
}

// mergeApproval is request approved with a token named probe and read.
func mergeApproval(request map[string]any) map[string]any {
	body := map[string]any{"approve": true, "name": "probe", "scopes": []string{"read"}}
	for key, value := range request {
		body[key] = value
	}
	return body
}

func slicesOf(value string, count int) []string {
	out := make([]string, count)
	for i := range out {
		out[i] = value
	}
	return out
}
