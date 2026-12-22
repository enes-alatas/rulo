package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/enes-alatas/rulo/internal/loop"
)

// claudeProxyForwards reports whether the Claude proxy forwards a request:
// the model requests claude sends on a claude.ai login, which probe C on
// #928 found to be POST /v1/messages and nothing else, and the token count
// beside it. Anything else the hub's token could reach, the sessions API
// first, is refused (ADR-0058).
func claudeProxyForwards(method, path string) bool {
	return method == http.MethodPost && (path == "/v1/messages" || path == "/v1/messages/count_tokens")
}

// maxRefusalsLogged is how many refused requests the Claude proxy logs for
// one loop. The first ones are what a new CLI's model requests look like;
// past them a loop only repeats itself, or probes, and its log would
// grow with it.
const maxRefusalsLogged = 16

// maxLoggedPath and maxLoggedMethod are how much of a refused request's
// path and method the log keeps: both are the loop's to choose.
const (
	maxLoggedPath   = 200
	maxLoggedMethod = 16
)

// proxyRefusals remembers, per loop, the refused requests the Claude proxy
// has logged. A CLI whose model requests use a path the proxy doesn't
// forward fails every turn on it, and the first refusal logged, method and
// path only, is the measurement of that path (#1997).
type proxyRefusals struct {
	mu     sync.Mutex
	logged map[string]map[string]bool
}

// first reports whether this refusal is one to log: a method and path the
// loop has not been logged refused on, while it has fewer than
// maxRefusalsLogged.
func (refusals *proxyRefusals) first(loopID, method, path string) bool {
	refusals.mu.Lock()
	defer refusals.mu.Unlock()
	if refusals.logged == nil {
		refusals.logged = map[string]map[string]bool{}
	}
	seen := refusals.logged[loopID]
	key := method + " " + path
	if seen[key] || len(seen) >= maxRefusalsLogged {
		return false
	}
	if seen == nil {
		seen = map[string]bool{}
		refusals.logged[loopID] = seen
	}
	seen[key] = true
	return true
}

// cutForLog cuts text to at most limit bytes, on a rune's start.
func cutForLog(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "…"
}

type claudeTokenKey struct{}

// ClaudeProxyHandler is the Claude proxy, served on the loop listener under
// loop.ClaudeProxyPath (ADR-0058). A contained loop's claude sends its model
// requests here, logged in with the loop's own hub token; the proxy admits
// that token alone, and forwards the request to Anthropic's API with the
// token of the loop's Claude login in its place, read at each request so a
// refresh or a move reaches the next one (ADR-0060). No Claude credential
// enters a workstation. The response streams back as it comes, unredacted: it is
// the model's answer to the loop, which the hub records, and redacts, from
// the loop's own stream.
func (server *Server) ClaudeProxyHandler() http.Handler {
	upstream, _ := url.Parse(server.ClaudeAPIBase)
	proxy := &httputil.ReverseProxy{
		Rewrite: func(request *httputil.ProxyRequest) {
			request.SetURL(upstream)
			request.Out.Host = upstream.Host
			// the loop's own credential goes no further than the hub
			request.Out.Header.Del("X-Api-Key")
			request.Out.Header.Set("Authorization", "Bearer "+request.In.Context().Value(claudeTokenKey{}).(string))
		},
		// a model response is a stream: each event reaches claude as it comes
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			server.Log.Warn("Claude proxy: Anthropic's API unreachable", "err", err)
			writeClaudeProxyError(w, http.StatusBadGateway, "api_error", "the hub can't reach Anthropic's API")
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		caller, ok := server.mcpCaller(w, r)
		if !ok {
			return
		}
		path := strings.TrimPrefix(r.URL.Path, loop.ClaudeProxyPath)
		if !claudeProxyForwards(r.Method, path) {
			method, logged := cutForLog(r.Method, maxLoggedMethod), cutForLog(path, maxLoggedPath)
			if server.claudeProxyRefusals.first(caller.ID, method, logged) {
				server.Log.Warn("Claude proxy: refused a request it does not forward",
					"loop", caller.Name, "method", method, "path", logged)
			}
			writeClaudeProxyError(w, http.StatusNotFound, "not_found_error", "the Claude proxy forwards model requests only")
			return
		}
		login, _ := caller.Login()
		token, err := loop.ClaudeTokenFor(r.Context(), server.Store, login)
		if err != nil {
			server.Log.Warn("Claude proxy: the loop's Claude token can't be read", "loop", caller.Name, "login", login, "err", err)
		}
		if token == "" {
			// claude reads this as a refused login, which holds the loop
			writeClaudeProxyError(w, http.StatusUnauthorized, "authentication_error", "the loop's Claude login is not signed in on the hub")
			return
		}
		out := r.Clone(context.WithValue(r.Context(), claudeTokenKey{}, token))
		out.URL.Path, out.URL.RawPath = path, ""
		proxy.ServeHTTP(w, out)
	})
}

// writeClaudeProxyError answers in the shape Anthropic's API answers an
// error in, which is the shape claude reads.
func writeClaudeProxyError(w http.ResponseWriter, status int, kind, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type":  "error",
		"error": map[string]string{"type": kind, "message": message},
	})
}
