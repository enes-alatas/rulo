//go:build integration

package itest

import (
	"crypto/aes"
	"crypto/cipher"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/enes-alatas/rulo/internal/datadir"
)

// signInSwitch is the agent sign-in switch as Settings reads it.
type signInSwitch struct {
	On      bool   `json:"on"`
	Address string `json:"address"`
	OnBy    string `json:"on_by"`
}

// resourceDocument and serverDocument are the two metadata documents, as
// much of each as an agent reads to find where to sign in.
type resourceDocument struct {
	Resource             string   `json:"resource"`
	AuthorizationServers []string `json:"authorization_servers"`
	ScopesSupported      []string `json:"scopes_supported"`
}

type serverDocument struct {
	Issuer                        string   `json:"issuer"`
	AuthorizationEndpoint         string   `json:"authorization_endpoint"`
	TokenEndpoint                 string   `json:"token_endpoint"`
	RegistrationEndpoint          string   `json:"registration_endpoint"`
	ScopesSupported               []string `json:"scopes_supported"`
	GrantTypesSupported           []string `json:"grant_types_supported"`
	CodeChallengeMethodsSupported []string `json:"code_challenge_methods_supported"`
	TokenEndpointAuthMethods      []string `json:"token_endpoint_auth_methods_supported"`
	IssParameterSupported         bool     `json:"authorization_response_iss_parameter_supported"`
}

const (
	resourceDocumentPath = "/.well-known/oauth-protected-resource/manage/mcp"
	serverDocumentPath   = "/.well-known/oauth-authorization-server"
)

// fetchDocument GETs path on a listener with no credential, as an agent
// does, and decodes a 200 into out. It returns the status.
func fetchDocument(t *testing.T, listener, path string, out any) int {
	t.Helper()
	resp, err := http.Get(listener + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusOK && out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			t.Fatalf("%s%s: %v in %s", listener, path, err, body)
		}
	}
	return resp.StatusCode
}

// manageChallengeOf is the WWW-Authenticate a tokenless call to the
// management MCP on listener answers with, which has to be a 401.
func manageChallengeOf(t *testing.T, listener string) string {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, listener+"/manage/mcp", strings.NewReader(mcpInitialize))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("a tokenless call on %s/manage/mcp: %d, want 401", listener, resp.StatusCode)
	}
	return resp.Header.Get("WWW-Authenticate")
}

// signInKey is the key agent sign-in holds in the database, "" while off.
// The row is sealed under the hub key (ADR-0046), so a copy of the
// database alone holds no key: this opens it with hub.key, as the hub
// does, and fails on a row that isn't sealed.
func signInKey(t *testing.T, dataDir string) string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+datadir.DBPath(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var stored string
	if err := db.QueryRow(`SELECT value FROM settings WHERE key = 'manage_signin'`).Scan(&stored); err != nil || stored == "" {
		return ""
	}
	encoded, ok := strings.CutPrefix(stored, "sealed:v1:")
	if !ok {
		t.Fatalf("the switch is kept unsealed: %.24s…", stored)
	}
	hexKey, err := os.ReadFile(filepath.Join(dataDir, "hub.key"))
	if err != nil {
		t.Fatal(err)
	}
	hubKey, err := hex.DecodeString(strings.TrimSpace(string(hexKey)))
	if err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(hubKey)
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(sealed) < aead.NonceSize() {
		t.Fatalf("the switch's sealed value is malformed: %v", err)
	}
	plain, err := aead.Open(nil, sealed[:aead.NonceSize()], sealed[aead.NonceSize():], nil)
	if err != nil {
		t.Fatalf("the switch doesn't open under hub.key: %v", err)
	}
	var signIn struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(plain, &signIn); err != nil {
		t.Fatal(err)
	}
	return signIn.Key
}

// An agent that signs in with OAuth finds where to start from the
// management MCP's 401, once an admin has switched agent sign-in on
// (ADR-0067). Until then the hub publishes nothing; while it is on, each
// listener names its own address as the issuer and the control room's as
// the approval page, and the loop listener serves none of it.
func TestAnAgentFindsWhereToSignInOnceAnAdminSwitchesItOn(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	hub := startServerArgs(t, dataDir, "--runtime", "bare", "--cloud-listen", "127.0.0.1:0", "--cloud-loopback-address")
	member := hub.signedInAs("mia", "member")
	admin := hub.signedInAs("ada", "admin")
	listeners := []string{hub.baseURL, hub.cloudURL}

	assertDark := func(when string) {
		t.Helper()
		for _, listener := range append(listeners, hub.mcpURL) {
			for _, path := range []string{resourceDocumentPath, serverDocumentPath} {
				if got := fetchDocument(t, listener, path, nil); got != http.StatusNotFound {
					t.Errorf("%s: %s%s = %d, want 404", when, listener, path, got)
				}
			}
		}
		for _, listener := range listeners {
			if challenge := manageChallengeOf(t, listener); challenge != "" {
				t.Errorf("%s: the 401 on %s names %q, want a bare 401", when, listener, challenge)
			}
		}
	}
	assertDark("before the switch")

	var view signInSwitch
	if resp, body := hub.asCookie("GET", "/api/settings/manage-signin", member, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("a member reads the switch: %d %s", resp.StatusCode, body)
	} else if _ = json.Unmarshal(body, &view); view.On {
		t.Fatalf("a fresh hub's switch: %+v, want off", view)
	}
	on := map[string]any{"on": true, "address": hub.baseURL}
	if resp, body := hub.asCookie("PUT", "/api/settings/manage-signin", member, on); resp.StatusCode != http.StatusForbidden {
		t.Errorf("a member switches sign-in on: %d %s, want 403", resp.StatusCode, body)
	}
	for _, address := range []string{"http://control.example.test", hub.baseURL + "/settings", "ftp://127.0.0.1", ""} {
		if resp, body := hub.asCookie("PUT", "/api/settings/manage-signin", admin, map[string]any{"on": true, "address": address}); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("switching on at %q: %d %s, want 400", address, resp.StatusCode, body)
		}
	}
	assertDark("after refused switches")

	resp, body := hub.asCookie("PUT", "/api/settings/manage-signin", admin, on)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("an admin switches sign-in on: %d %s", resp.StatusCode, body)
	}
	if _ = json.Unmarshal(body, &view); !view.On || view.Address != hub.baseURL || view.OnBy != "ada" {
		t.Fatalf("the switch after ada turned it on: %+v, want on at %s by ada", view, hub.baseURL)
	}
	if strings.Contains(string(body), signInKey(t, dataDir)) {
		t.Fatal("the switch's answer carries its key")
	}
	firstKey := signInKey(t, dataDir)

	// The cloud listener has no address yet, so it has no issuer to name.
	for _, path := range []string{resourceDocumentPath, serverDocumentPath} {
		if got := fetchDocument(t, hub.cloudURL, path, nil); got != http.StatusNotFound {
			t.Errorf("the cloud listener with no address: %s = %d, want 404", path, got)
		}
	}
	if challenge := manageChallengeOf(t, hub.cloudURL); challenge != "" {
		t.Errorf("the cloud listener with no address: the 401 names %q, want a bare 401", challenge)
	}
	if resp, body := hub.do("PUT", "/api/settings/cloud/address", map[string]string{"address": hub.cloudURL}); resp.StatusCode != http.StatusOK {
		t.Fatalf("set the cloud address: %d %s", resp.StatusCode, body)
	}

	for _, issuer := range listeners {
		var resource resourceDocument
		if got := fetchDocument(t, issuer, resourceDocumentPath, &resource); got != http.StatusOK {
			t.Fatalf("%s%s = %d, want 200", issuer, resourceDocumentPath, got)
		}
		if resource.Resource != issuer+"/manage/mcp" || !slices.Equal(resource.AuthorizationServers, []string{issuer}) ||
			!slices.Equal(resource.ScopesSupported, []string{"read", "run", "configure", "credentials"}) {
			t.Errorf("the resource document on %s: %+v", issuer, resource)
		}
		var server serverDocument
		if got := fetchDocument(t, issuer, serverDocumentPath, &server); got != http.StatusOK {
			t.Fatalf("%s%s = %d, want 200", issuer, serverDocumentPath, got)
		}
		want := serverDocument{
			Issuer: issuer, AuthorizationEndpoint: hub.baseURL + "/oauth/authorize",
			TokenEndpoint: issuer + "/oauth/token", RegistrationEndpoint: issuer + "/oauth/register",
			ScopesSupported:     []string{"read", "run", "configure", "credentials"},
			GrantTypesSupported: []string{"authorization_code"}, CodeChallengeMethodsSupported: []string{"S256"},
			TokenEndpointAuthMethods: []string{"none"}, IssParameterSupported: true,
		}
		gotJSON, _ := json.Marshal(server)
		wantJSON, _ := json.Marshal(want)
		if string(gotJSON) != string(wantJSON) {
			t.Errorf("the server document on %s:\n got %s\nwant %s", issuer, gotJSON, wantJSON)
		}
		if challenge, want := manageChallengeOf(t, issuer), `Bearer resource_metadata="`+issuer+resourceDocumentPath+`"`; challenge != want {
			t.Errorf("the 401 on %s names %q, want %q", issuer, challenge, want)
		}
	}
	for _, path := range []string{resourceDocumentPath, serverDocumentPath} {
		if got := fetchDocument(t, hub.mcpURL, path, nil); got != http.StatusNotFound {
			t.Errorf("the loop listener: %s = %d, want 404", path, got)
		}
	}
	if resp, _ := hub.raw("GET", serverDocumentPath, nil, map[string]string{"Host": "rebound.example.test"}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("the operator listener's document for a Host it doesn't answer to: %d, want 403", resp.StatusCode)
	}

	// On again at the same address keeps it; another is refused until off.
	if resp, body := hub.asCookie("PUT", "/api/settings/manage-signin", admin, on); resp.StatusCode != http.StatusOK || signInKey(t, dataDir) != firstKey {
		t.Errorf("on again at the same address: %d %s, key kept %v", resp.StatusCode, body, signInKey(t, dataDir) == firstKey)
	}
	moved := map[string]any{"on": true, "address": strings.Replace(hub.baseURL, "127.0.0.1", "localhost", 1)}
	if resp, body := hub.asCookie("PUT", "/api/settings/manage-signin", admin, moved); resp.StatusCode != http.StatusConflict {
		t.Errorf("on at another address while on: %d %s, want 409", resp.StatusCode, body)
	}

	if resp, body := hub.asCookie("PUT", "/api/settings/manage-signin", admin, map[string]any{"on": false}); resp.StatusCode != http.StatusOK {
		t.Fatalf("an admin switches sign-in off: %d %s", resp.StatusCode, body)
	}
	assertDark("after the switch went off")

	if resp, body := hub.asCookie("PUT", "/api/settings/manage-signin", admin, moved); resp.StatusCode != http.StatusOK {
		t.Fatalf("on again from the moved address: %d %s", resp.StatusCode, body)
	}
	if key := signInKey(t, dataDir); key == "" || key == firstKey {
		t.Error("switching on again kept the old key; every earlier registration has to end")
	}
	var server serverDocument
	fetchDocument(t, hub.cloudURL, serverDocumentPath, &server)
	if server.AuthorizationEndpoint != moved["address"].(string)+"/oauth/authorize" {
		t.Errorf("after the move the approval page is %s, want on %s", server.AuthorizationEndpoint, moved["address"])
	}
}
