package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/enes-alatas/rulo/internal/store"
)

// The cloud listener (ADR-0056) is how a loop in a Claude Code cloud
// session reaches the hub: over the internet, through the tunnel or proxy
// the operator puts in front of it. It serves /mcp for cloud loops' tokens,
// the management MCP for management tokens (ADR-0067) and, while an admin
// has agent sign-in on, its sign-in documents, registration and token
// endpoint, the address check, and the hooks' routes when the hub takes
// hook posts (ADR-0059, ADR-0073), and nothing else. Any host on the
// internet can reach its parser, so every bound below applies before a
// token is read.

// Bounds on a cloud listener request, all applied before authentication.
const (
	// cloudMaxBody is far above any send_message call: an attachment is a
	// path, never the bytes. A cloud loop's file comes to its own route,
	// whose bound rises only once its headers pass (ADR-0073).
	cloudMaxBody        = 1 << 20
	cloudMaxHeaderBytes = 16 << 10
	cloudHeaderTimeout  = 10 * time.Second
	cloudReadTimeout    = 30 * time.Second
	// cloudWriteTimeout covers the handler too, so it bounds a send_message
	// call from its first byte to its answer.
	cloudWriteTimeout = 2 * time.Minute
	cloudIdleTimeout  = 60 * time.Second
)

// cloudCheckPrefix is the address check's route. Its last segment is a
// value the hub issued (IssueCloudCheck).
const cloudCheckPrefix = "/mcp/check/"

// CloudHTTPServer is the server the cloud listener runs on, with the size
// and time bounds a listener facing the internet needs. handler is
// CloudHandler's, wrapped as the hub wraps its others.
func CloudHTTPServer(handler http.Handler) *http.Server {
	return &http.Server{
		Handler:           handler,
		MaxHeaderBytes:    cloudMaxHeaderBytes,
		ReadHeaderTimeout: cloudHeaderTimeout,
		ReadTimeout:       cloudReadTimeout,
		WriteTimeout:      cloudWriteTimeout,
		IdleTimeout:       cloudIdleTimeout,
	}
}

// CloudHandler serves the cloud listener: the loop listener's /mcp for a
// cloud loop's token alone, the management MCP for a management token
// alone and its sign-in paths while agent sign-in is on, the address
// check, and the hooks' routes while CloudHooks is set.
// Every response goes through redacted, the hub's
// response redactor, which rewrites JSON and event-stream bodies, but two:
// the SessionStart answer, the connections and the prompt as text/plain,
// which the hooks' route writes past it on purpose (ADR-0059), and the
// sign-in's token answer, whose token the redactor masks by its shape.
// The hooks' route's other text/plain answers, its refusals and 404s,
// carry no secret. Every other path is 404, the brokered servers' included: they
// carry organisation credentials, and putting them on the internet is a
// decision of its own.
func (server *Server) CloudHandler(redacted func(http.Handler) http.Handler) http.Handler {
	routed := cloudRouted{mcp: server.mcpHandler(server.cloudMCPCall), manage: server.manageMCPHandler()}
	return http.HandlerFunc(func(unredacted http.ResponseWriter, r *http.Request) {
		// a route check's probe answers before any bound, token or body
		// read; any other value, or none, goes on as if it were absent
		if route, ok := cloudRouteOf(r.URL.Path); ok && route.probed && server.redeemRouteCheck(r) {
			unredacted.WriteHeader(http.StatusNoContent)
			return
		}
		limit := int64(cloudMaxBody)
		if r.URL.Path == cloudHooksPath {
			limit = cloudMaxHookBody
		}
		// an attachment's post gets its own bound once its headers pass,
		// and until then this one (ADR-0073)
		raw := r.Body
		r.Body = http.MaxBytesReader(unredacted, r.Body, limit)
		r = r.WithContext(context.WithValue(r.Context(), cloudListenerKey{}, true))
		redacted(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if route, ok := cloudRouteOf(r.URL.Path); ok {
				route.serve(server, routed, cloudExchange{w: w, unredacted: unredacted, r: r, raw: raw})
				return
			}
			if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, cloudCheckPrefix) &&
				server.cloudChecks.redeem(strings.TrimPrefix(r.URL.Path, cloudCheckPrefix), time.Now()) {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			http.NotFound(w, r)
		})).ServeHTTP(unredacted, r)
	})
}

// cloudRoute is one path the cloud listener serves besides the address
// check's. The address check probes each probed one through the public
// address (#1760), so a path added here is checked with no second edit.
type cloudRoute struct {
	path string
	// method is the one a session uses on the path, and the probe's.
	method string
	// probed is whether the check asks the public address for the path.
	// The management MCP isn't: the operator listener serves it too, so a
	// proxy that routes it there works.
	probed bool
	serve  func(*Server, cloudRouted, cloudExchange)
}

// cloudRouted is the handlers CloudHandler builds once for its routes.
type cloudRouted struct{ mcp, manage http.Handler }

// cloudExchange is one request on a cloud route: w redacts, unredacted is
// what the hooks' route writes past the redactor on purpose, and raw is
// the body before the listener's bound.
type cloudExchange struct {
	w, unredacted http.ResponseWriter
	r             *http.Request
	raw           io.ReadCloser
}

// cloudRoutes are the cloud listener's paths, the check's aside.
var cloudRoutes = []cloudRoute{
	{path: "/mcp", method: http.MethodPost, probed: true, serve: func(_ *Server, routed cloudRouted, exchange cloudExchange) {
		routed.mcp.ServeHTTP(exchange.w, exchange.r)
	}},
	{path: manageMCPPath, method: http.MethodPost, serve: func(_ *Server, routed cloudRouted, exchange cloudExchange) {
		routed.manage.ServeHTTP(exchange.w, exchange.r)
	}},
	// where an agent that signs in starts, while an admin has agent
	// sign-in on (ADR-0067); 404 otherwise
	{path: protectedResourcePath, method: http.MethodGet, serve: func(server *Server, _ cloudRouted, exchange cloudExchange) {
		server.handleManageMetadata(exchange.w, exchange.r)
	}},
	{path: authServerMetadataPath, method: http.MethodGet, serve: func(server *Server, _ cloudRouted, exchange cloudExchange) {
		server.handleManageMetadata(exchange.w, exchange.r)
	}},
	{path: oauthRegisterPath, method: http.MethodPost, serve: func(server *Server, _ cloudRouted, exchange cloudExchange) {
		server.handleOAuthRegister(exchange.w, exchange.r)
	}},
	{path: oauthTokenPath, method: http.MethodPost, serve: func(server *Server, _ cloudRouted, exchange cloudExchange) {
		server.handleOAuthToken(exchange.w, exchange.r)
	}},
	{path: cloudHooksPath, method: http.MethodPost, probed: true, serve: func(server *Server, _ cloudRouted, exchange cloudExchange) {
		server.handleCloudHook(exchange.w, exchange.unredacted, exchange.r)
	}},
	{path: cloudAttachPath, method: http.MethodPost, probed: true, serve: func(server *Server, _ cloudRouted, exchange cloudExchange) {
		server.handleCloudAttach(exchange.w, exchange.unredacted, exchange.r, exchange.raw)
	}},
}

func cloudRouteOf(path string) (cloudRoute, bool) {
	for _, route := range cloudRoutes {
		if route.path == path {
			return route, true
		}
	}
	return cloudRoute{}, false
}

// routeCheckParam carries a route check's value. A query parameter, not a
// header: a proxy that routes by path keeps the query and may drop a
// header it doesn't know.
const routeCheckParam = "spool_check"

// redeemRouteCheck spends the value r carries, reporting whether it was
// one the hub issued. It reads the URL's query alone: never a form, which
// would read a body before the listener's bound.
func (server *Server) redeemRouteCheck(r *http.Request) bool {
	value := r.URL.Query().Get(routeCheckParam)
	return value != "" && server.cloudChecks.redeem(value, time.Now())
}

// IssueCloudCheck returns a fresh address-check value: the hub requests
// /mcp/check/<value>, or a probed route with it as spool_check, through
// its public address, and a 204 proves the request reached this hub's
// cloud listener. The value answers once, within cloudCheckTTL of being
// issued.
func (server *Server) IssueCloudCheck() string {
	return server.cloudChecks.issue(time.Now())
}

const (
	// cloudCheckTTL is how long an issued value answers.
	cloudCheckTTL = 60 * time.Second
	// cloudCheckCap is how many values can be outstanding. Only the hub
	// issues them, one per path a check asks for, four today, so the cap
	// is never reached in use; it keeps the set bounded whatever calls
	// IssueCloudCheck.
	cloudCheckCap = 32
)

// cloudChecks is the set of address-check values the hub has issued and
// not yet seen come back. It keeps each value's SHA-256, not the value, so
// a lookup's timing says nothing about any value the hub holds. The zero
// value is ready to use.
type cloudChecks struct {
	mu     sync.Mutex
	issued map[[sha256.Size]byte]time.Time
}

func (checks *cloudChecks) issue(now time.Time) string {
	encoded := rand.Text() // 26 base32 characters, 130 bits

	checks.mu.Lock()
	defer checks.mu.Unlock()
	if checks.issued == nil {
		checks.issued = map[[sha256.Size]byte]time.Time{}
	}
	checks.expire(now)
	if len(checks.issued) >= cloudCheckCap {
		// Every one left is still live: the oldest gives way, so a check
		// that runs now is never refused for one that ran before it.
		var oldest [sha256.Size]byte
		var oldestAt time.Time
		for hash, issuedAt := range checks.issued {
			if oldestAt.IsZero() || issuedAt.Before(oldestAt) {
				oldest, oldestAt = hash, issuedAt
			}
		}
		delete(checks.issued, oldest)
	}
	checks.issued[sha256.Sum256([]byte(encoded))] = now
	return encoded
}

// redeem reports whether value was issued within cloudCheckTTL and has not
// been redeemed, and spends it.
func (checks *cloudChecks) redeem(value string, now time.Time) bool {
	hash := sha256.Sum256([]byte(value))
	checks.mu.Lock()
	defer checks.mu.Unlock()
	checks.expire(now)
	if _, ok := checks.issued[hash]; !ok {
		return false
	}
	delete(checks.issued, hash)
	return true
}

// expire drops every value older than cloudCheckTTL. The caller holds mu.
func (checks *cloudChecks) expire(now time.Time) {
	for hash, issuedAt := range checks.issued {
		if now.Sub(issuedAt) >= cloudCheckTTL {
			delete(checks.issued, hash)
		}
	}
}

// runningCloudLoop admits a cloud loop's token alone, and only while the
// loop runs: a contained loop's token that leaks out of its workstation is
// still useless from the internet, and a cloud loop's outlives its
// sessions, so a paused loop's is refused at once and taken again on its
// resume (ADR-0061).
func runningCloudLoop(caller *store.Loop) bool {
	return caller.Runtime == store.RuntimeCloud && caller.Status == store.StatusActive
}

// cloudMCPCall admits a request to the cloud listener's /mcp from a
// running cloud loop's own session, named in cloudSessionHeader, at any
// time, and holds its tool calls back unless a turn of it runs
// (ADR-0061): every session in the loop's environment holds the token, a
// session someone starts there by hand included. The handshake stays
// open between turns, since a client refused there stays failed into the
// next one. held is the reason its tool calls are refused, nil in a turn.
// A refusal is logged with the loop, so a turn the hub wrongly thinks
// ended shows up.
func (server *Server) cloudMCPCall(r *http.Request, caller *store.Loop) (admitted bool, held error) {
	if !runningCloudLoop(caller) || server.CloudHooks == nil {
		return false, nil
	}
	session := cloudSession(r.Header)
	if !cloudSessionID.MatchString(session) {
		server.Log.Warn("cloud mcp call refused", "loop", caller.Name, "reason", "no session id")
		return false, nil
	}
	if err := server.CloudHooks.MCPSession(r.Context(), caller.ID, session); err != nil {
		server.Log.Warn("cloud mcp call refused", "loop", caller.Name, "session", session, "reason", err.Error())
		return false, nil
	}
	return true, server.CloudHooks.MCPCall(r.Context(), caller.ID, session)
}
