package claude

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// fixtureModelsToken is a synthetic token the stand-in API accepts.
const fixtureModelsToken = "sk-ant-oat01-fixture-models"

// The list is read page by page with the login's token as a bearer, and
// comes back in the API's order.
func TestListModelsReadsEveryPage(t *testing.T) {
	var asked []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Query().Get("after_id"))
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer "+fixtureModelsToken ||
			r.Header.Get("anthropic-version") == "" {
			http.Error(w, "{}", http.StatusNotFound)
			return
		}
		if r.URL.Query().Get("after_id") == "" {
			fmt.Fprint(w, `{"data":[{"id":"claude-opus-9-1","display_name":"Claude Opus 9.1","max_input_tokens":2000000,"lifecycle":"active"}],"has_more":true,"last_id":"claude-opus-9-1"}`)
			return
		}
		fmt.Fprint(w, `{"data":[{"id":"claude-old","lifecycle":"deprecated","retires_at":"2027-01-22T20:00:00Z"}],"has_more":false}`)
	}))
	defer api.Close()
	listed, err := ListModels(context.Background(), api.URL, fixtureModelsToken)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 2 || listed[0].ID != "claude-opus-9-1" || listed[0].MaxInputTokens != 2_000_000 || listed[1].ID != "claude-old" {
		t.Errorf("listed %+v, want both pages in order", listed)
	}
	if fmt.Sprint(asked) != "[ claude-opus-9-1]" {
		t.Errorf("pages asked after %q, want the start then the first page's last id", asked)
	}
	retires := time.Date(2027, 1, 22, 20, 0, 0, 0, time.UTC)
	if listed[1].Retired(retires.Add(-time.Second)) || !listed[1].Retired(retires) || listed[0].Retired(retires) {
		t.Error("a deprecated model is retired from its retirement time on, and an active one never")
	}
}

// A refused token is ErrModelsRefused; any other failure names the status
// and never repeats the API's answer, and a redirect is not followed.
func TestListModelsFailuresSayNoMoreThanTheStatus(t *testing.T) {
	for _, answer := range []struct {
		status  int
		refused bool
	}{{401, true}, {403, true}, {500, false}, {302, false}} {
		api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if answer.status == 302 {
				w.Header().Set("Location", "https://elsewhere.example/v1/models")
			}
			w.WriteHeader(answer.status)
			fmt.Fprint(w, `{"error":{"message":"secret-looking upstream text"}}`)
		}))
		_, err := ListModels(context.Background(), api.URL, fixtureModelsToken)
		api.Close()
		if err == nil || errors.Is(err, ErrModelsRefused) != answer.refused {
			t.Errorf("%d: %v, want refused %v", answer.status, err, answer.refused)
			continue
		}
		if strings.Contains(err.Error(), "upstream") || !strings.Contains(err.Error(), fmt.Sprint(answer.status)) {
			t.Errorf("%d: %q, want the status and none of the answer", answer.status, err)
		}
	}
}

// An answer over the size bound is refused rather than read.
func TestListModelsRefusesAnOversizedAnswer(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[],"pad":"`+strings.Repeat("x", modelsMaxBytes)+`"}`)
	}))
	defer api.Close()
	if _, err := ListModels(context.Background(), api.URL, fixtureModelsToken); err == nil || !strings.Contains(err.Error(), "ran over") {
		t.Errorf("an oversized answer: %v, want refused", err)
	}
}

// A request that fails on the way names its cause, not its URL: the URL
// carries an after_id taken from the API's own answer.
func TestListModelsFailureLeavesTheURLOut(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("after_id") == "" {
			fmt.Fprint(w, `{"data":[{"id":"claude-opus-9-1"}],"has_more":true,"last_id":"planted-by-the-answer"}`)
			return
		}
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
	}))
	defer api.Close()
	_, err := ListModels(context.Background(), api.URL, fixtureModelsToken)
	if err == nil || strings.Contains(err.Error(), "planted") || strings.Contains(err.Error(), "?") {
		t.Errorf("a dropped connection: %v, want an error without the request's URL", err)
	}
}
