//go:build integration

package itest

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// modelListsToken is the setup-token the model list stand-in accepts:
// synthetic, never a real one.
const modelListsToken = "sk-ant-oat01-itestmodellists00000000000000"

// modelListsView is the part of the model list that carries each Claude
// login's list (ADR-0076).
type modelListsView struct {
	ReadDaily bool `json:"read_daily"`
	Logins    []struct {
		Name    string `json:"name"`
		ReadAt  int64  `json:"read_at"`
		Error   string `json:"error"`
		Checked string `json:"checked"`
		Models  []struct {
			ID            string `json:"id"`
			DisplayName   string `json:"display_name"`
			ContextWindow int    `json:"context_window"`
			Priced        bool   `json:"priced"`
		} `json:"models"`
	} `json:"logins"`
}

// modelListAPI stands in for Anthropic's model list. It answers the
// model list on modelListsToken only, fails while down is set, and
// records every path it is asked for.
type modelListAPI struct {
	*httptest.Server
	mu    sync.Mutex
	down  bool
	asked []string
}

func newModelListAPI(t *testing.T) *modelListAPI {
	t.Helper()
	api := &modelListAPI{}
	api.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.mu.Lock()
		defer api.mu.Unlock()
		api.asked = append(api.asked, r.URL.Path)
		switch {
		case r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer "+modelListsToken:
			http.Error(w, `{"error":{"type":"authentication_error"}}`, http.StatusUnauthorized)
		case api.down:
			http.Error(w, `{"error":{"type":"overloaded_error"}}`, 529)
		default:
			_, _ = w.Write([]byte(`{"data":[
				{"type":"model","id":"claude-opus-9-1","display_name":"Claude Opus 9.1","max_input_tokens":2000000,"lifecycle":"active"},
				{"type":"model","id":"claude-haiku-5-5","display_name":"Claude Haiku 5.5","max_input_tokens":1000000,"lifecycle":"active"},
				{"type":"model","id":"claude-gone-1","display_name":"Gone","lifecycle":"deprecated","retires_at":"2026-01-01T00:00:00Z"}
			],"has_more":false}`))
		}
	}))
	t.Cleanup(api.Close)
	return api
}

func (api *modelListAPI) setDown(down bool) {
	api.mu.Lock()
	defer api.mu.Unlock()
	api.down = down
}

// modelListsOf reads hub's model list for the part that carries each
// login's list.
func modelListsOf(t *testing.T, hub *server) modelListsView {
	t.Helper()
	var view modelListsView
	hub.mustJSON("GET", "/api/models", nil, &view)
	return view
}

// The hub reads the model list with the login's own token and offers it
// beside the aliases (ADR-0076): a model the release doesn't know takes
// its listed context window, a retired one is left out, a failed read
// keeps the last good list and says why, and turned off the hub reads
// and offers nothing.
func TestTheHubOffersEachLoginsModelList(t *testing.T) {
	t.Parallel()
	api := newModelListAPI(t)
	hub := startServerArgs(t, t.TempDir(), "--runtime", "bare", "--cloud-api-base", api.URL)

	// with no token yet, the start's read says so and calls nobody
	within(t, 10*time.Second, "the start's read", func() bool {
		view := modelListsOf(t, hub)
		return len(view.Logins) == 1 && view.Logins[0].Error == "signed_out"
	})
	hub.mustJSON("PUT", "/api/settings", map[string]any{"claude_oauth_token": modelListsToken}, nil)
	var view modelListsView
	hub.mustJSON("POST", "/api/models/read", nil, &view)
	if !view.ReadDaily || len(view.Logins) != 1 {
		t.Fatalf("after read now: %+v, want on and the default's list", view)
	}
	listed := view.Logins[0]
	if listed.Name != "default" || listed.Error != "" || listed.ReadAt == 0 || listed.Checked != "stored" || len(listed.Models) != 2 {
		t.Fatalf("the default's list = %+v, want two models, read, no error", listed)
	}
	if opus := listed.Models[0]; opus.ID != "claude-opus-9-1" || opus.DisplayName != "Claude Opus 9.1" || opus.ContextWindow != 2_000_000 || opus.Priced {
		t.Errorf("first model = %+v, want claude-opus-9-1 with its window, unpriced", opus)
	}
	if haiku := listed.Models[1]; haiku.ID != "claude-haiku-5-5" || !haiku.Priced {
		t.Errorf("second model = %+v, want claude-haiku-5-5, priced", haiku)
	}

	// a loop on a model the release doesn't know shows its listed window
	hub.createLoop("listed", map[string]any{"model": "claude-opus-9-1"})
	hub.message("listed", "fill some context")
	hub.waitTurn("listed", 30*time.Second, func(tr turn) bool { return strings.Contains(tr.ResultText, "fill some context") })
	if got := hub.loop("listed").ContextLimitTokens; got != 2_000_000 {
		t.Errorf("a loop on a listed model: context_limit_tokens = %d, want the listed 2000000", got)
	}

	// a failed read keeps the list and says why, in a code
	api.setDown(true)
	hub.mustJSON("POST", "/api/models/read", map[string]string{"claude_login": "default"}, &view)
	if got := view.Logins[0]; got.Error != "unreachable" || got.ReadAt != listed.ReadAt || len(got.Models) != 2 {
		t.Errorf("after a failed read: %+v, want unreachable with the last good list", got)
	}
	hub.wantRefusal("POST", "/api/models/read", map[string]string{"claude_login": "nobody"}, 400, "claude_login")

	// turned off, the hub offers no list and reads none
	hub.mustJSON("PUT", "/api/settings", map[string]any{"model_list_read_daily": false}, nil)
	if view := modelListsOf(t, hub); view.ReadDaily || len(view.Logins) != 0 {
		t.Errorf("turned off: %+v, want off and no list", view)
	}
	hub.wantRefusal("POST", "/api/models/read", nil, 409, "model_lists_off")
	if got := hub.loop("listed").ContextLimitTokens; got != 0 {
		t.Errorf("turned off, a loop on a listed model: context_limit_tokens = %d, want unknown", got)
	}

	api.mu.Lock()
	defer api.mu.Unlock()
	for _, path := range api.asked {
		if path != "/v1/models" {
			t.Errorf("the hub asked the API for %s; the model list is the one call it makes for models", path)
		}
	}
}
