package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/enes-alatas/rulo/internal/managementtoken"
	"github.com/enes-alatas/rulo/internal/redact"
	"github.com/enes-alatas/rulo/internal/store"
)

// An agent that signs in with OAuth (ADR-0067) registers, sends its
// operator's browser to the control room to be approved, and exchanges the
// code the approval gives it for a management token. Registration stores
// nothing: the client_id is the registration, signed with the key the
// switch made. The approval is an admin's, through two /api calls the
// approval page makes. The code lives in memory for a minute and is
// exchanged once, under PKCE S256, for an ordinary management token
// minted then and not before.

const (
	// oauthAuthorizationPath checks an approval's request and says what the
	// page shows; oauthApprovalPath approves or denies it. Both are an
	// admin's, under the guard.
	oauthAuthorizationPath = "/api/oauth/authorization"
	oauthApprovalPath      = "/api/oauth/approval"
)

// Registration's bounds: the client_id carries the registration into every
// approval URL and onto the page.
const (
	oauthMaxRedirectURIs   = 5
	oauthMaxRedirectURILen = 512
	oauthMaxAgentNameRunes = 64
	oauthMaxStateLen       = 1024
)

// The codes an approval hands back.
const (
	oauthCodeTTL = 60 * time.Second
	// oauthCodeCap bounds the codes held at once. Only an admin's approval
	// issues one, so it is never reached in use; it keeps the set bounded
	// whatever calls the approval.
	oauthCodeCap = 64
)

// oauthClient is a registration, which the client_id carries whole.
type oauthClient struct {
	Name         string   `json:"n"`
	RedirectURIs []string `json:"r"`
	// Issuer is the listener the agent registered on, the one its approval
	// names as iss and whose token endpoint alone takes its code.
	Issuer   string `json:"i"`
	IssuedAt int64  `json:"t"`
}

// oauthError is an OAuth error answer: error and error_description.
type oauthError struct {
	Error       string `json:"error"`
	Description string `json:"error_description,omitempty"`
}

func writeOAuthError(w http.ResponseWriter, status int, code, description string) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, status, oauthError{Error: code, Description: description})
}

// signInKey is the switch's key as bytes.
func signInKey(signIn *store.ManageSignIn) ([]byte, error) {
	key, err := base64.RawURLEncoding.DecodeString(signIn.Key)
	if err != nil || len(key) != manageSignInKeyBytes {
		return nil, errors.New("agent sign-in's key is malformed")
	}
	return key, nil
}

// signClient is client as a client_id: its JSON, base64url, a dot, and
// the JSON's HMAC-SHA256 under key.
func signClient(key []byte, client oauthClient) (string, error) {
	raw, err := json.Marshal(client)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(payload))
	return payload + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

// openClient is the registration clientID carries, if key signed it: one
// signed before the switch last went on, or not by the hub, is refused.
func openClient(key []byte, clientID string) (oauthClient, bool) {
	payload, signature, ok := strings.Cut(clientID, ".")
	if !ok {
		return oauthClient{}, false
	}
	got, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil {
		return oauthClient{}, false
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(payload))
	if !hmac.Equal(got, mac.Sum(nil)) {
		return oauthClient{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return oauthClient{}, false
	}
	var client oauthClient
	if err := json.Unmarshal(raw, &client); err != nil || client.Issuer == "" || len(client.RedirectURIs) == 0 {
		return oauthClient{}, false
	}
	return client, true
}

// redirectHost is the host an approval for rawURI is sent to, with its
// port if it names one, or why rawURI can't be registered. It is https
// with a host, or http on localhost or a loopback address, for an agent
// on the operator's machine, with no userinfo or fragment (OAuth 2.1).
// The whole URI has to be printable ASCII, an international host in its
// punycode form and the rest percent-encoded, so the host the page leads
// with is the one the browser goes to, and no bidi override in a path or
// query reorders the URI the page shows.
func redirectHost(rawURI string) (string, error) {
	if len(rawURI) > oauthMaxRedirectURILen {
		return "", fmt.Errorf("a redirect URI is at most %d bytes", oauthMaxRedirectURILen)
	}
	for _, char := range []byte(rawURI) {
		if char <= ' ' || char > '~' {
			return "", fmt.Errorf("%q: give a redirect URI in printable ASCII, the host in punycode and the rest percent-encoded", rawURI)
		}
	}
	parsed, err := url.Parse(rawURI)
	if err != nil || parsed.Opaque != "" || parsed.Host == "" {
		return "", fmt.Errorf("%q is not an absolute URL with a host", rawURI)
	}
	if parsed.User != nil {
		return "", fmt.Errorf("%q carries userinfo, which a redirect URI can't", rawURI)
	}
	if parsed.Fragment != "" || strings.Contains(rawURI, "#") {
		return "", fmt.Errorf("%q carries a fragment, which a redirect URI can't", rawURI)
	}
	host := parsed.Hostname()
	switch parsed.Scheme {
	case "https":
	case "http":
		if !loopbackHost(host) {
			return "", fmt.Errorf("%q: plain http is only for localhost or a loopback address", rawURI)
		}
	default:
		return "", fmt.Errorf("%q: a redirect URI is https, or http on localhost", rawURI)
	}
	return strings.ToLower(parsed.Host), nil
}

func loopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// checkAgentName is why name can't be an agent's, or nil.
func checkAgentName(name string) error {
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > oauthMaxAgentNameRunes {
		return fmt.Errorf("an agent's name is at most %d characters", oauthMaxAgentNameRunes)
	}
	for _, char := range name {
		if unicode.In(char, unicode.Cc, unicode.Cf) {
			return errors.New("an agent's name holds no control or format characters")
		}
	}
	return nil
}

// handleOAuthRegister registers an agent (RFC 7591): it answers a signed
// client_id carrying the registration and the listener's issuer, and
// writes nothing. Every client is public, and only the code grant is
// offered. While agent sign-in is off it is 404.
func (server *Server) handleOAuthRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	signIn, issuer, ok := server.manageSignInFor(w, r)
	if !ok {
		return
	}
	var req struct {
		ClientName              string   `json:"client_name"`
		RedirectURIs            []string `json:"redirect_uris"`
		GrantTypes              []string `json:"grant_types"`
		ResponseTypes           []string `json:"response_types"`
		TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", "the body is not a JSON registration")
		return
	}
	if len(req.RedirectURIs) == 0 || len(req.RedirectURIs) > oauthMaxRedirectURIs {
		writeOAuthError(w, http.StatusBadRequest, "invalid_redirect_uri",
			fmt.Sprintf("register 1 to %d redirect URIs", oauthMaxRedirectURIs))
		return
	}
	var firstHost string
	for _, uri := range req.RedirectURIs {
		host, err := redirectHost(uri)
		if err != nil {
			writeOAuthError(w, http.StatusBadRequest, "invalid_redirect_uri", err.Error())
			return
		}
		if firstHost == "" {
			firstHost = host
		}
	}
	name := strings.TrimSpace(req.ClientName)
	if err := checkAgentName(name); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", err.Error())
		return
	}
	if name == "" {
		name = firstHost
	}
	if method := req.TokenEndpointAuthMethod; method != "" && method != "none" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata",
			"every client is public here: token_endpoint_auth_method is none, and PKCE stands in for a secret")
		return
	}
	if len(req.GrantTypes) > 0 && !slices.Contains(req.GrantTypes, "authorization_code") {
		writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", "the authorization_code grant is the one offered")
		return
	}
	if len(req.ResponseTypes) > 0 && !slices.Contains(req.ResponseTypes, "code") {
		writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", "the code response type is the one offered")
		return
	}
	key, err := signInKey(signIn)
	if err != nil {
		server.Log.Error("agent sign-in: register", "err", err)
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	now := time.Now()
	client := oauthClient{Name: name, RedirectURIs: req.RedirectURIs, Issuer: issuer, IssuedAt: now.Unix()}
	clientID, err := signClient(key, client)
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id": clientID, "client_id_issued_at": client.IssuedAt, "client_name": name,
		"redirect_uris": req.RedirectURIs, "grant_types": []string{"authorization_code"},
		"response_types": []string{"code"}, "token_endpoint_auth_method": "none",
	})
}

// oauthAuthorizationRequest is what the agent sent the operator's browser
// to the approval page with, which the page hands the two /api calls.
type oauthAuthorizationRequest struct {
	ClientID            string `json:"client_id"`
	RedirectURI         string `json:"redirect_uri"`
	ResponseType        string `json:"response_type"`
	State               string `json:"state"`
	CodeChallenge       string `json:"code_challenge"`
	CodeChallengeMethod string `json:"code_challenge_method"`
	Resource            string `json:"resource"`
	Scope               string `json:"scope"`
}

// oauthAuthorization is a request checked: the switch, the agent and where
// its approval goes.
type oauthAuthorization struct {
	client       oauthClient
	clientID     string
	redirectHost string
}

// codeOAuthRequestInvalid is a request the approval page shows as an error
// and redirects nowhere for; codeOAuthOff is one made while agent sign-in
// is off.
const (
	codeOAuthRequestInvalid = "oauth_request_invalid"
	codeOAuthOff            = "oauth_off"
)

// checkAuthorization checks req before anything else is done with it, or
// answers why not. None of its refusals redirects: a request this can't
// trust has no redirect URI to trust either.
func (server *Server) checkAuthorization(w http.ResponseWriter, r *http.Request, req oauthAuthorizationRequest) (*oauthAuthorization, bool) {
	refuse := func(format string, args ...any) (*oauthAuthorization, bool) {
		server.jsonErrCode(w, http.StatusBadRequest, codeOAuthRequestInvalid, format, args...)
		return nil, false
	}
	signIn, err := server.manageSignIn(r.Context())
	if err != nil {
		server.jsonErr(w, http.StatusInternalServerError, "%v", err)
		return nil, false
	}
	if signIn == nil {
		server.jsonErrCode(w, http.StatusConflict, codeOAuthOff, "agent sign-in is off; an admin switches it on in Settings")
		return nil, false
	}
	key, err := signInKey(signIn)
	if err != nil {
		server.jsonErr(w, http.StatusInternalServerError, "%v", err)
		return nil, false
	}
	client, ok := openClient(key, req.ClientID)
	if !ok {
		return refuse("this agent isn't registered with this hub, or registered before agent sign-in was last switched on; connect it again")
	}
	if !slices.Contains(client.RedirectURIs, req.RedirectURI) {
		return refuse("the redirect URI isn't one this agent registered")
	}
	host, err := redirectHost(req.RedirectURI)
	if err != nil {
		return refuse("%v", err)
	}
	if req.ResponseType != "code" {
		return refuse("the response type is code, the one this hub offers")
	}
	if req.CodeChallengeMethod != "S256" || !pkceShaped(req.CodeChallenge) {
		return refuse("the request needs a PKCE challenge with the S256 method")
	}
	if req.Resource != "" && req.Resource != client.Issuer+manageMCPPath {
		return refuse("the resource isn't this hub's management MCP at %s", client.Issuer+manageMCPPath)
	}
	if len(req.State) > oauthMaxStateLen {
		return refuse("the state is at most %d bytes", oauthMaxStateLen)
	}
	return &oauthAuthorization{client: client, clientID: req.ClientID, redirectHost: host}, true
}

// pkceShaped reports whether value is a PKCE challenge's or verifier's
// shape: 43 to 128 unreserved characters (RFC 7636).
func pkceShaped(value string) bool {
	if len(value) < 43 || len(value) > 128 {
		return false
	}
	for _, char := range value {
		unreserved := char >= 'A' && char <= 'Z' || char >= 'a' && char <= 'z' || char >= '0' && char <= '9' || strings.ContainsRune("-._~", char)
		if !unreserved {
			return false
		}
	}
	return true
}

// oauthAuthorizationView is what the approval page shows: where the token
// will go, first, then the name the agent gave itself and what it asked.
type oauthAuthorizationView struct {
	RedirectHost string `json:"redirect_host"`
	RedirectURI  string `json:"redirect_uri"`
	AgentName    string `json:"agent_name"`
	// AskedScopes are the known scopes the request's scope named, shown as
	// asked, never ticked.
	AskedScopes []string `json:"asked_scopes"`
	// TokenName is a free name for the token, from the agent's, under the
	// loop-name rule.
	TokenName string `json:"token_name"`
	// ExpiresAt is the default end, 90 days from now, in Unix ms.
	ExpiresAt int64 `json:"expires_at"`
	// Scopes is every scope, for the admin to tick.
	Scopes []string `json:"scopes"`
}

// handleOAuthAuthorization checks an approval's request, for the page to
// show it or its error.
func (server *Server) handleOAuthAuthorization(w http.ResponseWriter, r *http.Request) {
	var req oauthAuthorizationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		server.jsonErr(w, http.StatusBadRequest, "bad json: %v", err)
		return
	}
	authorization, ok := server.checkAuthorization(w, r, req)
	if !ok {
		return
	}
	tokenName, err := server.freeTokenName(r.Context(), authorization.client.Name)
	if err != nil {
		server.jsonErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	asked := []string{}
	for _, scope := range strings.Fields(req.Scope) {
		if slices.Contains(managementtoken.Scopes, scope) && !slices.Contains(asked, scope) {
			asked = append(asked, scope)
		}
	}
	writeJSON(w, http.StatusOK, oauthAuthorizationView{
		RedirectHost: authorization.redirectHost, RedirectURI: req.RedirectURI, AgentName: authorization.client.Name,
		AskedScopes: asked, TokenName: tokenName, Scopes: managementtoken.Scopes,
		ExpiresAt: time.Now().Add(managementtoken.DefaultLife).UnixMilli(),
	})
}

// freeTokenName is agentName under the loop-name rule, with a number after
// it if a token holds that name.
func (server *Server) freeTokenName(ctx context.Context, agentName string) (string, error) {
	var base strings.Builder
	for _, char := range strings.ToLower(agentName) {
		switch {
		case char >= 'a' && char <= 'z', char >= '0' && char <= '9', char == '_', char == '-':
			base.WriteRune(char)
		case base.Len() > 0 && !strings.HasSuffix(base.String(), "-"):
			base.WriteByte('-')
		}
	}
	name := strings.Trim(base.String(), "-_")
	if len(name) > 28 {
		name = strings.TrimRight(name[:28], "-_")
	}
	if len(name) < 2 {
		name = "agent"
	}
	tokens, err := server.Store.ManagementTokens().List(ctx)
	if err != nil {
		return "", err
	}
	taken := map[string]bool{}
	for _, managementToken := range tokens {
		taken[managementToken.Name] = true
	}
	candidate := name
	for suffix := 2; taken[candidate]; suffix++ {
		candidate = name + "-" + strconv.Itoa(suffix)
	}
	return candidate, nil
}

// handleOAuthApproval approves or denies an approval's request. Either way
// it answers where the browser goes: the registered redirect URI with a
// code, the state and the issuer, or with access_denied. Approving takes
// the token's name, scopes and end, as a mint does; the token is minted at
// the exchange, owned by whoever approved.
func (server *Server) handleOAuthApproval(w http.ResponseWriter, r *http.Request) {
	var req struct {
		oauthAuthorizationRequest
		Approve   bool     `json:"approve"`
		Name      string   `json:"name"`
		Scopes    []string `json:"scopes"`
		ExpiresAt *int64   `json:"expires_at"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		server.jsonErr(w, http.StatusBadRequest, "bad json: %v", err)
		return
	}
	authorization, ok := server.checkAuthorization(w, r, req.oauthAuthorizationRequest)
	if !ok {
		return
	}
	answer := url.Values{"iss": {authorization.client.Issuer}}
	if req.State != "" {
		answer.Set("state", req.State)
	}
	if !req.Approve {
		answer.Set("error", "access_denied")
		server.Log.Info("agent sign-in denied", "agent", authorization.client.Name, "redirect_host", authorization.redirectHost, "by", authorOf(r, ""))
		writeJSON(w, http.StatusOK, map[string]string{"redirect": withQuery(req.RedirectURI, answer)})
		return
	}
	if !nameRe.MatchString(req.Name) {
		server.jsonErr(w, http.StatusBadRequest, "name must match %s", nameRe)
		return
	}
	scopes, err := managementtoken.ParseScopes(req.Scopes)
	if err != nil {
		server.jsonErr(w, http.StatusBadRequest, "%v", err)
		return
	}
	now := time.Now()
	expiresAt, err := tokenExpiry(now, req.ExpiresAt)
	if err != nil {
		server.jsonErr(w, http.StatusBadRequest, "%v", err)
		return
	}
	if taken, err := server.tokenNameTaken(r.Context(), req.Name); err != nil {
		server.jsonErr(w, http.StatusInternalServerError, "%v", err)
		return
	} else if taken {
		server.jsonErr(w, http.StatusConflict, "a management token named %s exists", req.Name)
		return
	}
	grant := &oauthGrant{
		clientID: authorization.clientID, issuer: authorization.client.Issuer, redirectURI: req.RedirectURI,
		challenge: req.CodeChallenge,
		token: store.ManagementToken{Name: req.Name, Scopes: scopes, ExpiresAt: expiresAt,
			SignInAgent: authorization.client.Name, SignInRedirectHost: authorization.redirectHost},
	}
	if who := callerOf(r); who != nil && who.user != nil {
		grant.token.OwnerUserID = who.user.ID
	}
	code, ok := server.oauthCodes.issue(grant, now)
	if !ok {
		server.jsonErr(w, http.StatusServiceUnavailable, "too many approvals are waiting for their agents; try again in a minute")
		return
	}
	answer.Set("code", code)
	server.Log.Info("agent sign-in approved", "agent", authorization.client.Name, "redirect_host", authorization.redirectHost,
		"name", req.Name, "scopes", strings.Join(scopes, ","), "by", authorOf(r, ""))
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"redirect": withQuery(req.RedirectURI, answer)})
}

func (server *Server) tokenNameTaken(ctx context.Context, name string) (bool, error) {
	tokens, err := server.Store.ManagementTokens().List(ctx)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(tokens, func(managementToken *store.ManagementToken) bool { return managementToken.Name == name }), nil
}

// withQuery is rawURI with values added to whatever query it has.
func withQuery(rawURI string, values url.Values) string {
	parsed, err := url.Parse(rawURI)
	if err != nil {
		return rawURI
	}
	query := parsed.Query()
	for key, list := range values {
		query[key] = list
	}
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

// oauthGrant is an approval waiting for its agent: what its code is bound
// to, and the token the exchange mints.
type oauthGrant struct {
	clientID, issuer, redirectURI, challenge string
	token                                    store.ManagementToken
	issuedAt                                 time.Time
	// spent is set by the first exchange, right or wrong; mintedID is the
	// token a right one minted, which a second use revokes.
	spent    bool
	mintedID string
	// reused is set when the code comes back after it was spent, so an
	// exchange still minting learns to revoke what it mints.
	reused bool
}

// oauthCodes are the codes approvals have handed out and not yet seen
// expire, by their SHA-256, so the hub holds no code itself. The zero value
// is ready to use.
type oauthCodes struct {
	mu   sync.Mutex
	held map[[sha256.Size]byte]*oauthGrant
}

func (codes *oauthCodes) prune(now time.Time) {
	for hash, grant := range codes.held {
		if now.Sub(grant.issuedAt) >= oauthCodeTTL {
			delete(codes.held, hash)
		}
	}
}

// issue holds grant and returns its code, 256 bits from crypto/rand, or
// false when oauthCodeCap codes are already held.
func (codes *oauthCodes) issue(grant *oauthGrant, now time.Time) (string, bool) {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw) // never fails (crypto/rand)
	code := base64.RawURLEncoding.EncodeToString(raw)
	codes.mu.Lock()
	defer codes.mu.Unlock()
	if codes.held == nil {
		codes.held = map[[sha256.Size]byte]*oauthGrant{}
	}
	codes.prune(now)
	if len(codes.held) >= oauthCodeCap {
		return "", false
	}
	grant.issuedAt = now
	codes.held[sha256.Sum256([]byte(code))] = grant
	return code, true
}

// take is code's grant, marked spent, and whether it was spent before:
// nil for a code never issued or past its minute.
func (codes *oauthCodes) take(code string, now time.Time) (grant oauthGrant, spentBefore, found bool) {
	codes.mu.Lock()
	defer codes.mu.Unlock()
	codes.prune(now)
	held, ok := codes.held[sha256.Sum256([]byte(code))]
	if !ok {
		return oauthGrant{}, false, false
	}
	spentBefore = held.spent
	held.reused = held.reused || spentBefore
	held.spent = true
	return *held, spentBefore, true
}

// minted records the token code's exchange minted, for a second use to
// revoke, and reports whether the code came back while it was minting, in
// which case the caller revokes it now.
func (codes *oauthCodes) minted(code, tokenID string) (reused bool) {
	codes.mu.Lock()
	defer codes.mu.Unlock()
	held, ok := codes.held[sha256.Sum256([]byte(code))]
	if !ok {
		return false
	}
	held.mintedID = tokenID
	return held.reused
}

// handleOAuthToken exchanges a code (the authorization_code grant) for the
// management token its approval chose, minted now. Everything wrong with a
// code answers invalid_grant alike. A code's first exchange spends it, right
// or wrong, and a second one revokes the token the first minted. While
// agent sign-in is off it is 404.
func (server *Server) handleOAuthToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	signIn, issuer, ok := server.manageSignInFor(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "the body is not a form")
		return
	}
	form := r.PostForm
	if form.Get("grant_type") != "authorization_code" {
		writeOAuthError(w, http.StatusBadRequest, "unsupported_grant_type", "authorization_code is the one grant offered")
		return
	}
	code, clientID, redirectURI, verifier := form.Get("code"), form.Get("client_id"), form.Get("redirect_uri"), form.Get("code_verifier")
	if code == "" || clientID == "" || redirectURI == "" || verifier == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "code, client_id, redirect_uri and code_verifier are each required")
		return
	}
	invalid := func() { writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "") }
	grant, spentBefore, found := server.oauthCodes.take(code, time.Now())
	if !found {
		invalid()
		return
	}
	if spentBefore {
		if grant.mintedID != "" {
			server.revokeReusedGrant(r.Context(), grant)
		}
		invalid()
		return
	}
	key, err := signInKey(signIn)
	if err != nil {
		server.Log.Error("agent sign-in: token", "err", err)
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	_, signed := openClient(key, clientID)
	verified := sha256.Sum256([]byte(verifier))
	if !signed || clientID != grant.clientID || redirectURI != grant.redirectURI || issuer != grant.issuer ||
		!pkceShaped(verifier) || base64.RawURLEncoding.EncodeToString(verified[:]) != grant.challenge {
		invalid()
		return
	}
	managementToken := grant.token
	managementToken.CreatedAt = time.Now().UnixMilli()
	token, err := server.Store.ManagementTokens().Mint(r.Context(), &managementToken)
	if errors.Is(err, store.ErrDuplicate) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "a management token took the approved name meanwhile; sign in again")
		return
	}
	if err != nil {
		server.Log.Error("agent sign-in: mint", "err", err)
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	if server.oauthCodes.minted(code, managementToken.ID) {
		grant.mintedID = managementToken.ID
		server.revokeReusedGrant(r.Context(), grant)
		invalid()
		return
	}
	server.Log.Info("management token minted by sign-in", "name", managementToken.Name, "id", managementToken.ID,
		"scopes", strings.Join(managementToken.Scopes, ","), "agent", managementToken.SignInAgent,
		"redirect_host", managementToken.SignInRedirectHost)
	answer := map[string]any{"access_token": token, "token_type": "Bearer", "scope": strings.Join(managementToken.Scopes, " ")}
	if managementToken.ExpiresAt != 0 {
		answer["expires_in"] = max(int64(1), (managementToken.ExpiresAt-managementToken.CreatedAt)/1000)
	}
	// the one answer whose point is a credential: past the redactor, which
	// masks a management token's shape wherever it sees one
	raw := redact.Past(w)
	raw.Header().Set("Cache-Control", "no-store")
	raw.Header().Set("Pragma", "no-cache")
	writeJSON(raw, http.StatusOK, answer)
}

// revokeReusedGrant revokes the token a code's first exchange minted, the
// code having come back (OAuth 2.1): whoever holds it now, the agent or
// someone who took the code on its way, is cut off.
func (server *Server) revokeReusedGrant(ctx context.Context, grant oauthGrant) {
	err := server.Store.ManagementTokens().Delete(ctx, grant.mintedID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		server.Log.Error("agent sign-in: revoke a reused code's token", "id", grant.mintedID, "err", err)
		return
	}
	server.Log.Warn("a sign-in code came back; its token is revoked", "name", grant.token.Name, "id", grant.mintedID,
		"agent", grant.token.SignInAgent)
}

// oauthOnOperatorListener is registration or the token endpoint on the
// operator listener, for an agent on the operator's machine, under the
// host, cross-site and body-size checks the management MCP has there.
func (server *Server) oauthOnOperatorListener(handler http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !server.hostAllowed(r.Host) {
			http.Error(w, "unexpected Host", http.StatusForbidden)
			return
		}
		if refusal := server.crossSiteRefusal(r); refusal != "" {
			http.Error(w, refusal, http.StatusForbidden)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxAPIBody)
		handler(w, r)
	}
}
