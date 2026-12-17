package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/enes-alatas/rulo/internal/bus"
	"github.com/enes-alatas/rulo/internal/store/sqlite"
	"github.com/enes-alatas/rulo/internal/users"
)

// guarded returns the guard wrapped around the session routes plus a stand-in
// for every other route, which records whether it was reached. Every refusal
// below has to stop short of that stand-in: a check that answers 403 *after*
// the route has already created a loop would read as a pass here and be no
// protection at all.
func guarded(t *testing.T, token string) (http.Handler, *bool) {
	t.Helper()
	return guardedOn(t, token, "127.0.0.1:8080")
}

// guardedOn is guarded with a say in where the hub believes it listens, which
// is what the Host and Origin checks are judged against.
func guardedOn(t *testing.T, token, listenAddr string) (http.Handler, *bool) {
	t.Helper()
	reached := false
	server := &Server{OperatorToken: token, ListenAddr: listenAddr, Users: testUsers(t)}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/login", server.handleLogin)
	mux.HandleFunc("POST /api/logout", server.handleLogout)
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	})
	return server.guard(mux), &reached
}

// A real token's length, and obviously not one: the leading run is what
// tells the secret scanner this is a fixture (scripts/secret-rules.awk).
const testToken = "fixture-aaaa-0123456789abcdef0123456789abcdef0123456789abcdef"

func TestGuardRefusals(t *testing.T) {
	cases := []struct {
		name   string
		method string
		path   string
		body   string
		header map[string]string
		want   int
	}{
		{
			name: "no credential at all", method: "GET", path: "/api/loops",
			want: http.StatusUnauthorized,
		},
		{
			name: "a wrong token", method: "GET", path: "/api/loops",
			header: map[string]string{"Authorization": "Bearer not-the-token"},
			want:   http.StatusUnauthorized,
		},
		{
			name: "the right token in the wrong scheme", method: "GET", path: "/api/loops",
			header: map[string]string{"Authorization": "Basic " + testToken},
			want:   http.StatusUnauthorized,
		},
		{
			// the cross-origin POST the issue is about: simple content type,
			// no preflight, and in a browser it would carry the cookie
			name: "a mutation from another page", method: "POST", path: "/api/loops",
			body: `{"name":"evil"}`,
			header: map[string]string{
				"Origin":       "http://attacker.example",
				"Content-Type": "text/plain",
				"Cookie":       SessionCookie + "=" + testToken,
			},
			want: http.StatusForbidden,
		},
		{
			name: "a fetch that declares itself cross-site", method: "POST", path: "/api/loops",
			body: `{"name":"evil"}`,
			header: map[string]string{
				"Sec-Fetch-Site": "cross-site",
				"Content-Type":   "application/json",
				"Cookie":         SessionCookie + "=" + testToken,
			},
			want: http.StatusForbidden,
		},
		{
			// DNS rebinding: the packet reaches the socket, but the browser
			// tells us which name the page used
			name: "a Host this hub does not answer to", method: "GET", path: "/api/loops",
			header: map[string]string{"Host": "spool.attacker.example"},
			want:   http.StatusForbidden,
		},
		{
			name: "a Host on a port this hub does not listen on", method: "GET", path: "/api/loops",
			header: map[string]string{"Host": "127.0.0.1:9999"},
			want:   http.StatusForbidden,
		},
		{
			name: "a body that is not json", method: "POST", path: "/api/loops",
			body: `{"name":"evil"}`,
			header: map[string]string{
				"Content-Type":  "application/x-www-form-urlencoded",
				"Authorization": "Bearer " + testToken,
			},
			want: http.StatusUnsupportedMediaType,
		},
		{
			name: "a file:// page's origin", method: "POST", path: "/api/loops",
			body: `{"name":"evil"}`,
			header: map[string]string{
				"Origin":        "null",
				"Content-Type":  "application/json",
				"Authorization": "Bearer " + testToken,
			},
			want: http.StatusForbidden,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handler, reached := guarded(t, testToken)
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req.Host = "127.0.0.1:8080"
			for name, value := range tc.header {
				if name == "Host" {
					req.Host = value
					continue
				}
				req.Header.Set(name, value)
			}
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, req)
			if recorder.Code != tc.want {
				t.Errorf("status = %d, want %d (body %s)", recorder.Code, tc.want, recorder.Body.String())
			}
			if *reached {
				t.Error("the request reached the route — a refusal after the work is not a refusal")
			}
		})
	}
}

func TestGuardAdmits(t *testing.T) {
	cases := []struct {
		name   string
		method string
		path   string
		body   string
		header map[string]string
	}{
		{
			name: "health, before there is a token to present", method: "GET", path: "/api/health",
		},
		{
			name: "version, for a bug report", method: "GET", path: "/api/version",
		},
		{
			name: "the token in a header", method: "GET", path: "/api/loops",
			header: map[string]string{"Authorization": "Bearer " + testToken},
		},
		{
			name: "the cookie the control room holds", method: "GET", path: "/api/loops",
			header: map[string]string{"Cookie": SessionCookie + "=" + testToken},
		},
		{
			name: "a same-origin mutation from the control room", method: "POST", path: "/api/loops",
			body: `{"name":"greeter"}`,
			header: map[string]string{
				"Origin":         "http://127.0.0.1:8080",
				"Sec-Fetch-Site": "same-origin",
				"Content-Type":   "application/json",
				"Cookie":         SessionCookie + "=" + testToken,
			},
		},
		{
			name: "a content type with a charset", method: "POST", path: "/api/loops",
			body: `{"name":"greeter"}`,
			header: map[string]string{
				"Content-Type":  "application/json; charset=utf-8",
				"Authorization": "Bearer " + testToken,
			},
		},
		{
			name: "localhost by name", method: "GET", path: "/api/loops",
			header: map[string]string{
				"Host":          "localhost:8080",
				"Authorization": "Bearer " + testToken,
			},
		},
		{
			// a bodiless POST is how pause, resume, wake and kill are called
			name: "a POST with no body at all", method: "POST", path: "/api/loops/greeter/pause",
			header: map[string]string{"Authorization": "Bearer " + testToken},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handler, reached := guarded(t, testToken)
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req.Host = "127.0.0.1:8080"
			for name, value := range tc.header {
				if name == "Host" {
					req.Host = value
					continue
				}
				req.Header.Set(name, value)
			}
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, req)
			if recorder.Code != http.StatusOK || !*reached {
				t.Errorf("status = %d, reached = %v; want 200 and the route reached (body %s)",
					recorder.Code, *reached, recorder.Body.String())
			}
		})
	}
}

// The control room trades the token for a cookie once, and the cookie is
// unreachable from script: a credential a page can read is a credential the
// next injected script exfiltrates.
func TestLoginIssuesAnHTTPOnlyCookie(t *testing.T) {
	handler, _ := guarded(t, testToken)

	req := httptest.NewRequest("POST", loginPath, strings.NewReader(`{"token":"`+testToken+`"}`))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("login = %d, want 200 (%s)", recorder.Code, recorder.Body.String())
	}
	cookies := recorder.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("login set %d cookies, want 1", len(cookies))
	}
	cookie := cookies[0]
	switch {
	case cookie.Name != SessionCookie:
		t.Errorf("cookie name = %q, want %q", cookie.Name, SessionCookie)
	case !cookie.HttpOnly:
		t.Error("the session cookie must be HttpOnly — script must not be able to read it")
	case cookie.SameSite != http.SameSiteStrictMode:
		t.Error("the session cookie must be SameSite=Strict — it must not ride a cross-site request")
	case cookie.MaxAge != int(users.SessionIdle.Seconds()):
		t.Errorf("cookie Max-Age = %d, want %d — without one a phone's browser drops it when closed", cookie.MaxAge, int(users.SessionIdle.Seconds()))
	}

	// And the wrong token buys nothing.
	bad := httptest.NewRequest("POST", loginPath, strings.NewReader(`{"token":"nope"}`))
	bad.Host = "127.0.0.1:8080"
	bad.Header.Set("Content-Type", "application/json")
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, bad)
	if recorder.Code != http.StatusUnauthorized {
		t.Errorf("login with a wrong token = %d, want 401", recorder.Code)
	}
	if got := recorder.Result().Cookies(); len(got) != 0 {
		t.Errorf("a refused login set %d cookies, want none", len(got))
	}
}

// A refusal is JSON like every other error the API returns, so the control
// room can tell "log in again" from "that failed" without parsing prose.
func TestUnauthorizedIsMachineReadable(t *testing.T) {
	handler, _ := guarded(t, testToken)
	req := httptest.NewRequest("GET", "/api/loops", nil)
	req.Host = "127.0.0.1:8080"
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)

	body, _ := io.ReadAll(recorder.Result().Body)
	var out map[string]string
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("refusal body is not json: %v (%s)", err, body)
	}
	if out["code"] != "no_operator_token" {
		t.Errorf("refusal code = %q, want no_operator_token", out["code"])
	}
}

// The control room's own assets are not behind the credential: the page that
// asks for the token has to load before anyone has presented one.
func TestGuardLeavesTheUIAlone(t *testing.T) {
	for _, path := range []string{"/", "/assets/index.js", "/loops/greeter"} {
		handler, reached := guarded(t, testToken)
		req := httptest.NewRequest("GET", path, nil)
		req.Host = "127.0.0.1:8080"
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, req)
		if !*reached {
			t.Errorf("GET %s was refused; the login page must be servable", path)
		}
	}
}

// A hub on a wildcard address is reachable by names it cannot enumerate, so
// it takes any literal IP as a Host — and still refuses a name, which is what
// a rebinding attack has to supply (ADR-0030).
func TestWildcardListenerTakesAddressesNotNames(t *testing.T) {
	cases := []struct {
		host string
		want int
	}{
		{host: "127.0.0.1:8080", want: http.StatusOK},
		{host: "192.168.1.20:8080", want: http.StatusOK},
		{host: "[::1]:8080", want: http.StatusOK},
		{host: "localhost:8080", want: http.StatusOK},
		// the rebinding move: a name the attacker controls, pointed at us
		{host: "spool.attacker.example:8080", want: http.StatusForbidden},
		{host: "spool.attacker.example", want: http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.host, func(t *testing.T) {
			handler, _ := guardedOn(t, testToken, "0.0.0.0:8080")
			req := httptest.NewRequest("GET", "/api/loops", nil)
			req.Host = tc.host
			req.Header.Set("Authorization", "Bearer "+testToken)
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, req)
			if recorder.Code != tc.want {
				t.Errorf("Host %q = %d, want %d", tc.host, recorder.Code, tc.want)
			}
		})
	}
}

// The posture ADR-0030 blesses: a hub behind a TLS proxy, reached as that
// proxy's name. The operator names it; nothing else is guessed.
func TestTrustedHostAdmitsTheProxysName(t *testing.T) {
	newHub := func() (http.Handler, *bool) {
		reached := false
		server := &Server{
			OperatorToken: testToken,
			ListenAddr:    "127.0.0.1:8080",
			TrustedHosts:  []string{"spool.example.com"},
			Users:         testUsers(t),
		}
		mux := http.NewServeMux()
		mux.HandleFunc("POST /api/login", server.handleLogin)
		mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
			reached = true
			w.WriteHeader(http.StatusOK)
		})
		return server.guard(mux), &reached
	}

	cases := []struct {
		name   string
		host   string
		origin string
		want   int
	}{
		{name: "the proxy's name, no port", host: "spool.example.com", want: http.StatusOK},
		{name: "the proxy's name with a port", host: "spool.example.com:443", want: http.StatusOK},
		{name: "its own origin", host: "spool.example.com", origin: "https://spool.example.com", want: http.StatusOK},
		{name: "loopback still works", host: "127.0.0.1:8080", want: http.StatusOK},
		{name: "a name nobody trusted", host: "spool.attacker.example", want: http.StatusForbidden},
		{
			name: "the trusted host as an attacker's origin", host: "spool.example.com",
			origin: "https://attacker.example", want: http.StatusForbidden,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handler, _ := newHub()
			req := httptest.NewRequest("GET", "/api/loops", nil)
			req.Host = tc.host
			req.Header.Set("Authorization", "Bearer "+testToken)
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, req)
			if recorder.Code != tc.want {
				t.Errorf("Host %q Origin %q = %d, want %d", tc.host, tc.origin, recorder.Code, tc.want)
			}
		})
	}
}

// The cookie is the token, so a session established over TLS must not be
// sent back in the clear. It cannot be unconditional: a hub on a plain-http
// LAN address would never receive the cookie again.
func TestSessionCookieIsSecureOverTLS(t *testing.T) {
	for _, tc := range []struct {
		name  string
		proto string
		want  bool
	}{
		{name: "plain http", proto: "", want: false},
		{name: "behind a TLS proxy", proto: "https", want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler, _ := guarded(t, testToken)
			req := httptest.NewRequest("POST", loginPath, strings.NewReader(`{"token":"`+testToken+`"}`))
			req.Host = "127.0.0.1:8080"
			req.Header.Set("Content-Type", "application/json")
			if tc.proto != "" {
				req.Header.Set("X-Forwarded-Proto", tc.proto)
			}
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, req)

			cookies := recorder.Result().Cookies()
			if len(cookies) != 1 {
				t.Fatalf("login set %d cookies, want 1", len(cookies))
			}
			if cookies[0].Secure != tc.want {
				t.Errorf("cookie Secure = %v, want %v", cookies[0].Secure, tc.want)
			}
		})
	}
}

// The two routes that need no credential are the two where a method mismatch
// is reachable by anyone. The guard lets them past the token check and
// nothing more; apiFallback refuses the wrong method, as on any route (#245).
// This lives at tier 1 because only here is the control room's catch-all
// behind the fallback, as it is in the shipped binary: `make server` skips
// vite, so tier 2 has none.
func TestSessionRoutesRefuseTheWrongMethod(t *testing.T) {
	for _, path := range []string{loginPath, logoutPath} {
		for _, method := range []string{http.MethodGet, http.MethodDelete} {
			t.Run(method+" "+path, func(t *testing.T) {
				rec := httptest.NewRecorder()
				shipped(t).ServeHTTP(rec, httptest.NewRequest(method, "http://127.0.0.1:8080"+path, nil))
				if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "POST" {
					t.Errorf("%s %s = %d, Allow %q; want 405, Allow POST", method, path, rec.Code, rec.Header().Get("Allow"))
				}
			})
		}
	}
}

// shipped is the whole API as the shipped binary serves it: the real route
// list, with an embedded control room, and so the UI's catch-all behind
// every route. A build without the UI registers no catch-all, which is why
// tier 2 (make itest builds without vite) cannot see what this sees (#245).
func shipped(t *testing.T) http.Handler {
	t.Helper()
	server := &Server{OperatorToken: testToken, ListenAddr: "127.0.0.1:8080", Users: testUsers(t),
		WebFS: fstest.MapFS{
			"index.html":    {Data: []byte("<!doctype html>")},
			"assets/app.js": {Data: []byte("console.log(1)")},
		}}
	return server.Handler()
}

// Under /api/ the answer is always JSON: a method the path does not take is
// 405 naming the ones it does, a path no route has is 404, and the control
// room's index.html is never the answer, with a 200 that says it worked.
func TestAPIRefusalsAreNeverTheUI(t *testing.T) {
	cases := []struct {
		method, path string
		code         int
		allow        string
	}{
		{"DELETE", "/api/settings", 405, "GET, PUT"},
		{"GET", "/api/loops/greeter/wake", 405, "POST"},
		{"POST", "/api/loops/greeter", 405, "GET, PATCH, DELETE"},
		{"GET", "/api/no-such-route", 404, ""},
		{"POST", "/api/loops/greeter/no-such-action", 404, ""},
	}
	for _, tc := range cases {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "http://127.0.0.1:8080"+tc.path, nil)
			req.Header.Set("Authorization", "Bearer "+testToken)
			rec := httptest.NewRecorder()
			shipped(t).ServeHTTP(rec, req)
			if rec.Code != tc.code {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.code, rec.Body)
			}
			if got := rec.Header().Get("Allow"); got != tc.allow {
				t.Errorf("Allow = %q, want %q", got, tc.allow)
			}
			var body struct{ Error string }
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Error == "" {
				t.Errorf("body is not the JSON error shape: %q", rec.Body)
			}
		})
	}
	// And the UI is still the UI.
	rec := httptest.NewRecorder()
	shipped(t).ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1:8080/loops/greeter", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<!doctype html>") {
		t.Errorf("GET /loops/greeter = %d %q, want the control room", rec.Code, rec.Body)
	}
}

// No other site can frame the control room (ADR-0067): every page it
// serves, a route the SPA owns, the root and an asset alike, says so.
func TestNoSiteCanFrameTheControlRoom(t *testing.T) {
	for _, path := range []string{"/", "/loops/greeter", "/settings", "/assets/app.js"} {
		rec := httptest.NewRecorder()
		shipped(t).ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1:8080"+path, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", path, rec.Code)
		}
		if policy := rec.Header().Get("Content-Security-Policy"); policy != "frame-ancestors 'none'" {
			t.Errorf("GET %s: Content-Security-Policy %q, want frame-ancestors 'none'", path, policy)
		}
	}
}

// A trusted entry without a port matches whatever port the request names —
// and "without a port" cannot be read off the presence of a colon, because
// an IPv6 literal is all colons. Judged by counting them, `[2001:db8::1]`
// would take the with-a-port branch and silently refuse the very requests
// a proxy on 8443 sends.
func TestTrustedIPv6LiteralIsNotMistakenForAPort(t *testing.T) {
	for _, host := range []string{"[2001:db8::1]", "[2001:db8::1]:8443"} {
		t.Run(host, func(t *testing.T) {
			server := &Server{
				OperatorToken: testToken,
				ListenAddr:    "127.0.0.1:8080",
				TrustedHosts:  []string{"[2001:db8::1]"},
			}
			if !server.hostAllowed(host) {
				t.Errorf("hostAllowed(%q) = false, want true", host)
			}
		})
	}
}

// testUsers is a Users over a fresh store, for the guard to look sessions
// up in.
func testUsers(t *testing.T) *users.Users {
	t.Helper()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return &users.Users{Store: db}
}

// TestAUserSessionIsHeldToTheChange: a username and password sign in to a
// cookie that names a session, not the token; while the one-time password
// is unchanged only /api/me, the change and sign-out answer; after the
// change the rest does; and signing out ends the session itself, so the
// same cookie is refused afterwards (ADR-0048).
func TestAUserSessionIsHeldToTheChange(t *testing.T) {
	userStore := testUsers(t)
	oneTime, err := userStore.Add(t.Context(), "dana", "admin")
	if err != nil {
		t.Fatal(err)
	}
	server := &Server{OperatorToken: testToken, ListenAddr: "127.0.0.1:8080", Users: userStore, Bus: bus.New()}
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+loginPath, server.handleLogin)
	mux.HandleFunc("POST "+logoutPath, server.handleLogout)
	mux.HandleFunc("GET "+mePath, server.handleMe)
	mux.HandleFunc("POST "+mePasswordPath, server.handleMePassword)
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	handler := server.guard(mux)
	call := func(method, path, cookie, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = "127.0.0.1:8080"
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if cookie != "" {
			req.Header.Set("Cookie", SessionCookie+"="+cookie)
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, req)
		return recorder
	}

	login := call("POST", loginPath, "", `{"username":"dana","password":"`+oneTime+`"}`)
	if login.Code != http.StatusOK || !strings.Contains(login.Body.String(), `"must_change_password":true`) {
		t.Fatalf("sign-in = %d %s; want 200 with a change due", login.Code, login.Body)
	}
	session := login.Result().Cookies()[0].Value
	if session == "" || session == testToken {
		t.Fatalf("the cookie holds %q; want a session ID", session)
	}
	if got := call("GET", "/api/loops", session, ""); got.Code != http.StatusForbidden ||
		!strings.Contains(got.Body.String(), codePasswordChangeRequired) {
		t.Fatalf("a route while the change is due = %d %s; want 403 %s", got.Code, got.Body, codePasswordChangeRequired)
	}
	if got := call("GET", mePath, session, ""); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"name":"dana"`) {
		t.Fatalf("/api/me while the change is due = %d %s", got.Code, got.Body)
	}
	if got := call("POST", mePasswordPath, session, `{"new_password":"`+oneTime+`"}`); got.Code != http.StatusBadRequest ||
		!strings.Contains(got.Body.String(), codePasswordReused) {
		t.Fatalf("reusing the one-time password = %d %s", got.Code, got.Body)
	}
	if got := call("POST", mePasswordPath, session, `{"new_password":"dana's own password"}`); got.Code != http.StatusOK {
		t.Fatalf("the change = %d %s", got.Code, got.Body)
	}
	if got := call("GET", "/api/loops", session, ""); got.Code != http.StatusOK {
		t.Fatalf("a route after the change = %d %s; want it reached", got.Code, got.Body)
	}
	if got := call("POST", logoutPath, session, ""); got.Code != http.StatusNoContent {
		t.Fatalf("sign-out = %d", got.Code)
	}
	if got := call("GET", "/api/loops", session, ""); got.Code != http.StatusUnauthorized {
		t.Fatalf("the cookie after sign-out = %d; want 401, the session ended", got.Code)
	}
	if got := call("POST", loginPath, "", `{"username":"dana","password":"wrong password"}`); got.Code != http.StatusUnauthorized ||
		!strings.Contains(got.Body.String(), codeBadCredentials) {
		t.Fatalf("a wrong password = %d %s", got.Code, got.Body)
	}
}

// TestACookieFromBeforeTheRenameKeepsItsSession: a browser signed in before
// the rename holds spool_operator. It stays signed in, and the response
// moves its session to rulo_operator and drops the old name. Signing out
// with both names ends both sessions (ADR-0074).
func TestACookieFromBeforeTheRenameKeepsItsSession(t *testing.T) {
	userStore := testUsers(t)
	oneTime, err := userStore.Add(t.Context(), "dana", "admin")
	if err != nil {
		t.Fatal(err)
	}
	server := &Server{OperatorToken: testToken, ListenAddr: "127.0.0.1:8080", Users: userStore, Bus: bus.New()}
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+loginPath, server.handleLogin)
	mux.HandleFunc("POST "+logoutPath, server.handleLogout)
	mux.HandleFunc("GET "+mePath, server.handleMe)
	handler := server.guard(mux)
	call := func(method, path, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = "127.0.0.1:8080"
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		for _, cookie := range cookies {
			req.AddCookie(cookie)
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, req)
		return recorder
	}
	signIn := func() string {
		t.Helper()
		login := call("POST", loginPath, `{"username":"dana","password":"`+oneTime+`"}`)
		if login.Code != http.StatusOK {
			t.Fatalf("sign-in = %d %s", login.Code, login.Body)
		}
		return login.Result().Cookies()[0].Value
	}

	old := signIn()
	me := call("GET", mePath, "", &http.Cookie{Name: "spool_operator", Value: old})
	if me.Code != http.StatusOK || !strings.Contains(me.Body.String(), `"name":"dana"`) {
		t.Fatalf("/api/me with the old cookie = %d %s; want dana, signed in", me.Code, me.Body)
	}
	set := map[string]*http.Cookie{}
	for _, cookie := range me.Result().Cookies() {
		set[cookie.Name] = cookie
	}
	if moved := set["rulo_operator"]; moved == nil || moved.Value != old || moved.MaxAge <= 0 || !moved.HttpOnly ||
		moved.SameSite != http.SameSiteStrictMode {
		t.Errorf("rulo_operator set as %+v; want the old cookie's session, HttpOnly and SameSite=Strict", moved)
	}
	if dropped := set["spool_operator"]; dropped == nil || dropped.MaxAge >= 0 {
		t.Errorf("spool_operator set as %+v; want it dropped", dropped)
	}
	if again := call("GET", mePath, "", &http.Cookie{Name: "rulo_operator", Value: old}); again.Code != http.StatusOK ||
		len(again.Result().Cookies()) != 0 {
		t.Errorf("/api/me with the moved cookie = %d, setting %v; want 200 and nothing set", again.Code, again.Result().Cookies())
	}

	current, stale := signIn(), signIn()
	if out := call("POST", logoutPath, "", &http.Cookie{Name: "rulo_operator", Value: current},
		&http.Cookie{Name: "spool_operator", Value: stale}); out.Code != http.StatusNoContent {
		t.Fatalf("sign-out = %d %s", out.Code, out.Body)
	}
	for name, session := range map[string]string{"rulo_operator": current, "spool_operator": stale} {
		if got := call("GET", mePath, "", &http.Cookie{Name: name, Value: session}); got.Code != http.StatusUnauthorized {
			t.Errorf("%s's session after signing out with both = %d; want 401", name, got.Code)
		}
	}
}
