//go:build integration

package itest

import (
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// The address check asks the public address for every path the cloud
// listener serves, besides its own. A proxy that routes one of them to
// the control room fails it, naming the path and what answered, and once
// the proxy routes them all the check passes. No probe carries a token
// (#1760).
func TestTheAddressCheckNamesAPathTheAddressMisroutes(t *testing.T) {
	t.Parallel()
	hub := startServerArgs(t, t.TempDir(), loopbackAddress...)
	var view cloudSettings
	hub.mustJSON("PUT", "/api/settings/cloud/listener", map[string]any{"on": true, "listen": "127.0.0.1:0"}, &view)
	listener := &url.URL{Scheme: "http", Host: view.Listener.Addr}
	room, err := url.Parse(hub.baseURL)
	if err != nil {
		t.Fatal(err)
	}

	// The stand-in for a reverse proxy that routes by path, as the guide's
	// Caddy block did before #1759 fixed it.
	var mu sync.Mutex
	toRoom := map[string]bool{"/hooks/attach": true}
	var tokens []string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		misrouted := toRoom[r.URL.Path]
		if auth := r.Header.Get("Authorization"); auth != "" {
			tokens = append(tokens, r.URL.Path)
		}
		mu.Unlock()
		target := listener
		if misrouted {
			target = room
		}
		httputil.NewSingleHostReverseProxy(target).ServeHTTP(w, r)
	}))
	t.Cleanup(proxy.Close)

	hub.mustJSON("PUT", "/api/settings/cloud/address", map[string]string{"address": proxy.URL}, &view)
	if view.Check == nil || view.Check.State != "failed" || view.Check.Stage != "route" {
		t.Fatalf("an address that sends /hooks/attach to the control room: %+v, want a failed route stage", view.Check)
	}
	if detail := view.Check.Detail; !strings.Contains(detail, "doesn't send /hooks/attach") ||
		!strings.Contains(detail, "Route /hooks/attach to the cloud listener") || strings.Contains(detail, "spool_check") {
		t.Errorf("the route stage's detail = %q, want the path, what answered and the fix, and no value", detail)
	}

	mu.Lock()
	delete(toRoom, "/hooks/attach")
	mu.Unlock()
	hub.mustJSON("POST", "/api/settings/cloud/check", nil, nil)
	hub.mustJSON("GET", "/api/settings/cloud", nil, &view)
	if view.Check == nil || view.Check.State != "ok" {
		t.Fatalf("an address that routes every path: %+v, want ok", view.Check)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(tokens) != 0 {
		t.Errorf("probes carried an Authorization header on %v", tokens)
	}
}
