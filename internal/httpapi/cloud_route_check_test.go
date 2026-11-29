package httpapi

import (
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// cloudAnswer is what a handler answered a request: its status, headers
// but the date, and body.
func cloudAnswer(t *testing.T, handler http.Handler, method, target string) (int, http.Header, string) {
	t.Helper()
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(method, target, nil))
	header := recorder.Header().Clone()
	header.Del("Date")
	return recorder.Code, header, recorder.Body.String()
}

// A route check's value the hub didn't issue, or has spent, changes
// nothing: the listener answers as if the request carried none (#1760).
func TestAnUnknownRouteCheckValueIsNoValue(t *testing.T) {
	server := cloudCheckServer(t, "")
	handler := server.CloudHandler(noRedaction)
	spent := server.IssueCloudCheck()
	if code, _, _ := cloudAnswer(t, handler, http.MethodPost, "/hooks?"+routeCheckParam+"="+spent); code != http.StatusNoContent {
		t.Fatalf("an issued value on /hooks answered %d, want 204", code)
	}
	for _, route := range cloudRoutes {
		if !route.probed {
			continue
		}
		code, header, body := cloudAnswer(t, handler, route.method, route.path)
		for _, value := range []string{"bogus", spent, ""} {
			gotCode, gotHeader, gotBody := cloudAnswer(t, handler, route.method, route.path+"?"+routeCheckParam+"="+value)
			if gotCode != code || !reflect.DeepEqual(gotHeader, header) || gotBody != body {
				t.Errorf("%s with value %q answered %d %v %q, want as with none: %d %v %q",
					route.path, value, gotCode, gotHeader, gotBody, code, header, body)
			}
		}
	}
}

// Only the cloud listener spends a route check's value: the operator
// listener, which a misrouting proxy sends a path to, neither answers 204
// nor spends it, so the value still answers on the cloud listener.
func TestOnlyTheCloudListenerSpendsARouteCheck(t *testing.T) {
	server := cloudCheckServer(t, "")
	value := server.IssueCloudCheck()
	target := cloudAttachPath + "?" + routeCheckParam + "=" + value
	if code, _, _ := cloudAnswer(t, server.Handler(), http.MethodPost, target); code == http.StatusNoContent {
		t.Fatal("the operator listener answered a route check 204")
	}
	if code, _, _ := cloudAnswer(t, server.CloudHandler(noRedaction), http.MethodPost, target); code != http.StatusNoContent {
		t.Errorf("after the operator listener saw it, the value answered %d on the cloud listener, want 204", code)
	}
}

// A probe the address answers wrongly names the path, the status and a
// bounded Content-Type, and nothing else of the answer: not its body nor
// another header. It sends no body, cookie or Authorization, and follows
// no redirect.
func TestARouteProbeQuotesOnlyTheStatusAndType(t *testing.T) {
	var mu sync.Mutex
	var seen []*http.Request
	var bodies []string
	room := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen, bodies = append(seen, r), append(bodies, string(body))
		mu.Unlock()
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
		case "/long":
			w.Header().Set("Content-Type", "text/html; "+strings.Repeat("x", 200))
			w.WriteHeader(http.StatusOK)
		default:
			http.SetCookie(w, &http.Cookie{Name: "spool_session", Value: "synthetic-cookie"})
			w.Header().Set("X-Room", "the room's own header")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, "<html>the control room's page</html>")
		}
	}))
	t.Cleanup(room.Close)
	server := cloudCheckServer(t, "")

	detail := server.probeCloudRoute(t.Context(), room.URL, cloudRoute{path: "/hooks/attach", method: http.MethodPost})
	if !strings.Contains(detail, "doesn't send /hooks/attach to this hub's cloud listener: it answered 200 text/html; charset=utf-8. Route /hooks/attach to the cloud listener's port, as /mcp/check/ is.") {
		t.Errorf("detail = %q, want the path, the status and type, and the fix", detail)
	}
	for _, leaked := range []string{"synthetic-cookie", "spool_session", "the room's own header", "control room's page", routeCheckParam} {
		if strings.Contains(detail, leaked) {
			t.Errorf("detail %q quotes %q", detail, leaked)
		}
	}
	if detail := server.probeCloudRoute(t.Context(), room.URL, cloudRoute{path: "/long", method: http.MethodPost}); len(detail) > 300 || !strings.Contains(detail, "x…") {
		t.Errorf("a long Content-Type's detail = %q, want it cut", detail)
	}
	if detail := server.probeCloudRoute(t.Context(), room.URL, cloudRoute{path: "/redirect", method: http.MethodPost}); !strings.Contains(detail, "it answered 302") {
		t.Errorf("a redirect's detail = %q, want the 302 named", detail)
	}

	mu.Lock()
	defer mu.Unlock()
	for i, req := range seen {
		if req.URL.Path == "/elsewhere" {
			t.Error("the probe followed a redirect")
		}
		if req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" || bodies[i] != "" {
			t.Errorf("the probe of %s sent Authorization %q, Cookie %q, body %q", req.URL.Path, req.Header.Get("Authorization"), req.Header.Get("Cookie"), bodies[i])
		}
	}
}
