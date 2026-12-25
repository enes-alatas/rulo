package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/enes-alatas/rulo/internal/managementtoken"
	"github.com/enes-alatas/rulo/internal/store"
)

// An agent that connects to a remote MCP server only through an OAuth
// sign-in finds where to sign in from the management MCP's 401 (ADR-0067).
// The hub is its own authorization server, and serves nothing of it until
// an admin switches sign-in on: that switch records the control room's
// address, where the approval page is, and a fresh key to sign
// registrations with. While it is on, each listener the management MCP is
// on serves two metadata documents naming that listener's own address, its
// issuer, and the 401 names the first of them.

const (
	// manageSignInPath is the switch, an admin's to turn and a member's to
	// read.
	manageSignInPath = "/api/settings/manage-signin"
	// protectedResourcePath is the management MCP's protected resource
	// metadata (RFC 9728), at the well-known path for /manage/mcp.
	protectedResourcePath = "/.well-known/oauth-protected-resource" + manageMCPPath
	// authServerMetadataPath is the hub's authorization server metadata
	// (RFC 8414).
	authServerMetadataPath = "/.well-known/oauth-authorization-server"
	// oauthRegisterPath, oauthTokenPath and oauthAuthorizePath are where
	// the metadata sends an agent: registration and the token endpoint on
	// the listener it reached, the approval page on the control room.
	oauthRegisterPath  = "/oauth/register"
	oauthTokenPath     = "/oauth/token"
	oauthAuthorizePath = "/oauth/authorize"
)

// manageSignInKeyBytes is the size of the key a switch-on makes.
const manageSignInKeyBytes = 32

// manageSignInView is the switch as the control room reads it. The key
// never leaves the hub.
type manageSignInView struct {
	On bool `json:"on"`
	// Address is the control room's address the approval page is on, and
	// that the metadata publishes, "" while it is off.
	Address string `json:"address"`
	// OnAt is when it was switched on, in Unix ms, 0 while it is off.
	OnAt int64 `json:"on_at"`
	// OnBy is who switched it on.
	OnBy string `json:"on_by,omitempty"`
}

// manageSignIn is the switch as it stands, nil while it is off.
func (server *Server) manageSignIn(ctx context.Context) (*store.ManageSignIn, error) {
	raw, err := server.Store.Settings().Get(ctx, store.SettingManageSignIn)
	if errors.Is(err, store.ErrNotFound) || (err == nil && raw == "") {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var signIn store.ManageSignIn
	if err := json.Unmarshal([]byte(raw), &signIn); err != nil {
		return nil, fmt.Errorf("read %s: %w", store.SettingManageSignIn, err)
	}
	return &signIn, nil
}

func viewOfManageSignIn(signIn *store.ManageSignIn) manageSignInView {
	if signIn == nil {
		return manageSignInView{}
	}
	return manageSignInView{On: true, Address: signIn.Address, OnAt: signIn.OnAt, OnBy: signIn.OnBy}
}

func (server *Server) handleGetManageSignIn(w http.ResponseWriter, r *http.Request) {
	signIn, err := server.manageSignIn(r.Context())
	if err != nil {
		server.jsonErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	writeJSON(w, http.StatusOK, viewOfManageSignIn(signIn))
}

// handlePutManageSignIn switches sign-in on or off. On takes the control
// room's address as the admin's browser has it, which has to be one the
// operator listener answers to (ADR-0030), and makes a new key. On while
// already on keeps it as it is for the same address, and refuses another:
// moving the address is switching off and on, which ends every
// registration signed with the old key. Off ends every approval and
// exchange from then on; a token already issued stays.
func (server *Server) handlePutManageSignIn(w http.ResponseWriter, r *http.Request) {
	var req struct {
		On      bool   `json:"on"`
		Address string `json:"address"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		server.jsonErr(w, http.StatusBadRequest, "bad json: %v", err)
		return
	}
	current, err := server.manageSignIn(r.Context())
	if err != nil {
		server.jsonErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	if !req.On {
		if current != nil {
			if err := server.Store.Settings().Set(r.Context(), store.SettingManageSignIn, ""); err != nil {
				server.jsonErr(w, http.StatusInternalServerError, "%v", err)
				return
			}
			server.Log.Info("agent sign-in switched off", "by", authorOf(r, ""))
		}
		writeJSON(w, http.StatusOK, manageSignInView{})
		return
	}
	address, err := server.controlRoomOrigin(req.Address)
	if err != nil {
		server.jsonErr(w, http.StatusBadRequest, "%v", err)
		return
	}
	if current != nil {
		if current.Address != address {
			server.jsonErr(w, http.StatusConflict,
				"agent sign-in is on at %s; switch it off, then on from the new address", current.Address)
			return
		}
		writeJSON(w, http.StatusOK, viewOfManageSignIn(current))
		return
	}
	key := make([]byte, manageSignInKeyBytes)
	_, _ = rand.Read(key) // never fails (crypto/rand)
	signIn := store.ManageSignIn{Address: address, Key: base64.RawURLEncoding.EncodeToString(key),
		OnAt: time.Now().UnixMilli(), OnBy: authorOf(r, "")}
	raw, err := json.Marshal(signIn)
	if err != nil {
		server.jsonErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	if err := server.Store.Settings().Set(r.Context(), store.SettingManageSignIn, string(raw)); err != nil {
		server.jsonErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	server.Log.Info("agent sign-in switched on", "address", address, "by", signIn.OnBy)
	writeJSON(w, http.StatusOK, viewOfManageSignIn(&signIn))
}

// controlRoomOrigin is raw as an origin, scheme and host alone, if it is
// one the operator listener answers to: the approval page has to be
// reached where a session is.
func (server *Server) controlRoomOrigin(raw string) (string, error) {
	origin, err := OriginOf(raw)
	if err != nil {
		return "", err
	}
	if !server.originAllowed(origin) {
		return "", fmt.Errorf("address %q is not one this hub's control room answers to; switch it on from the control room's own address, or name it with --trusted-host", raw)
	}
	return origin, nil
}

// OriginOf reads raw as an address a control room can have: http
// or https and a host, with nothing after it but a "/". Whether this hub
// answers to it is Server.AnswersTo.
func OriginOf(raw string) (string, error) {
	raw = strings.TrimSuffix(strings.TrimSpace(raw), "/")
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Hostname() == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", fmt.Errorf("address %q: give the control room's address, as http or https and a host", raw)
	}
	if parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Opaque != "" {
		return "", fmt.Errorf("address %q: the address alone, with no path, query or user", raw)
	}
	return parsed.Scheme + "://" + strings.ToLower(parsed.Host), nil
}

// manageIssuer is the issuer of the listener r came in on: the cloud
// address on the cloud listener, and on the operator listener the address
// r named, which its host check has passed. "" on a cloud listener with no
// address set, where nothing of the sign-in is served.
//
// The scheme believes X-Forwarded-Proto, as overTLS does, though not for
// overTLS's reason. A caller who forges it gets documents naming a wrong
// issuer, and only that caller reads them: registration and the token
// endpoint key on the issuer the client_id carries, so a forged scheme can
// break no sign-in but the forger's own.
func (server *Server) manageIssuer(r *http.Request) (string, error) {
	if r.Context().Value(cloudListenerKey{}) != nil {
		return server.storedCloudAddress(r.Context())
	}
	scheme := "http"
	if overTLS(r) {
		scheme = "https"
	}
	return scheme + "://" + strings.ToLower(r.Host), nil
}

// protectedResourceMetadata is RFC 9728's document for the management MCP.
type protectedResourceMetadata struct {
	Resource               string   `json:"resource"`
	AuthorizationServers   []string `json:"authorization_servers"`
	ScopesSupported        []string `json:"scopes_supported"`
	BearerMethodsSupported []string `json:"bearer_methods_supported"`
	ResourceName           string   `json:"resource_name"`
}

// authServerMetadata is RFC 8414's document for the hub as the
// management MCP's authorization server.
type authServerMetadata struct {
	Issuer                            string   `json:"issuer"`
	AuthorizationEndpoint             string   `json:"authorization_endpoint"`
	TokenEndpoint                     string   `json:"token_endpoint"`
	RegistrationEndpoint              string   `json:"registration_endpoint"`
	ScopesSupported                   []string `json:"scopes_supported"`
	ResponseTypesSupported            []string `json:"response_types_supported"`
	GrantTypesSupported               []string `json:"grant_types_supported"`
	TokenEndpointAuthMethodsSupported []string `json:"token_endpoint_auth_methods_supported"`
	CodeChallengeMethodsSupported     []string `json:"code_challenge_methods_supported"`
	// AuthorizationResponseIssParameterSupported says the approval's
	// redirect carries iss (RFC 9207).
	AuthorizationResponseIssParameterSupported bool `json:"authorization_response_iss_parameter_supported"`
}

// handleManageMetadata serves one of the two documents, each naming the
// issuer of the listener it was asked on. While sign-in is off, or on a
// cloud listener with no address, it is 404, as a path the listener
// doesn't serve is.
func (server *Server) handleManageMetadata(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	signIn, issuer, ok := server.manageSignInFor(w, r)
	if !ok {
		return
	}
	var document any
	switch r.URL.Path {
	case protectedResourcePath:
		document = protectedResourceMetadata{
			Resource: issuer + manageMCPPath, AuthorizationServers: []string{issuer},
			ScopesSupported: managementtoken.Scopes, BearerMethodsSupported: []string{"header"},
			ResourceName: "Rulo management MCP",
		}
	default:
		document = authServerMetadata{
			Issuer:                                     issuer,
			AuthorizationEndpoint:                      signIn.Address + oauthAuthorizePath,
			TokenEndpoint:                              issuer + oauthTokenPath,
			RegistrationEndpoint:                       issuer + oauthRegisterPath,
			ScopesSupported:                            managementtoken.Scopes,
			ResponseTypesSupported:                     []string{"code"},
			GrantTypesSupported:                        []string{"authorization_code"},
			TokenEndpointAuthMethodsSupported:          []string{"none"},
			CodeChallengeMethodsSupported:              []string{"S256"},
			AuthorizationResponseIssParameterSupported: true,
		}
	}
	writeJSON(w, http.StatusOK, document)
}

// manageSignInFor is the switch and r's listener's issuer, or false once
// it has answered: 404 while sign-in is off or the listener has no
// address, 500 on a store error.
func (server *Server) manageSignInFor(w http.ResponseWriter, r *http.Request) (*store.ManageSignIn, string, bool) {
	signIn, err := server.manageSignIn(r.Context())
	if err == nil && signIn != nil {
		var issuer string
		issuer, err = server.manageIssuer(r)
		if err == nil && issuer != "" {
			return signIn, issuer, true
		}
	}
	if err != nil {
		server.Log.Error("agent sign-in", "path", r.URL.Path, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return nil, "", false
	}
	http.NotFound(w, r)
	return nil, "", false
}

// manageChallenge is the WWW-Authenticate a 401 from the management MCP
// carries while sign-in is on, naming the protected resource metadata on
// r's listener, so an agent that signs in finds where to start from its
// first call. "" while it is off, or on a cloud listener with no address:
// the 401 is then bare, as it was before sign-in.
func (server *Server) manageChallenge(r *http.Request) string {
	signIn, err := server.manageSignIn(r.Context())
	if err != nil || signIn == nil {
		return ""
	}
	issuer, err := server.manageIssuer(r)
	if err != nil || issuer == "" {
		return ""
	}
	return `Bearer resource_metadata="` + issuer + protectedResourcePath + `"`
}

// manageMetadataOnOperatorListener is the two documents on the operator
// listener, under the host and cross-site checks the management MCP has
// there (ADR-0030). The host check matters twice: the documents name the
// address the request did.
func (server *Server) manageMetadataOnOperatorListener() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !server.hostAllowed(r.Host) {
			http.Error(w, "unexpected Host", http.StatusForbidden)
			return
		}
		if refusal := server.crossSiteRefusal(r); refusal != "" {
			http.Error(w, refusal, http.StatusForbidden)
			return
		}
		server.handleManageMetadata(w, r)
	}
}
