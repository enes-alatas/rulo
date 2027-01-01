package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/enes-alatas/rulo/internal/store"
	"github.com/enes-alatas/rulo/internal/store/sqlite/sqlitetest"
)

// On a machine that can't run gVisor the API refuses it with what to run:
// a create leaves no loop, and an edit saves nothing it asked for (ADR-0077).
func TestGVisorIsRefusedWhereItIsNotReady(t *testing.T) {
	ctx := context.Background()
	db, err := sqlitetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Loops().Create(ctx, &store.Loop{ID: "l1", Name: "aster", Mission: "m", Runtime: store.RuntimeDocker,
		WorkspaceMode: store.WorkspaceNone, Pacing: store.PacingFixed, Status: store.StatusActive}); err != nil {
		t.Fatal(err)
	}
	server := &Server{Store: db, DefaultRuntime: store.RuntimeDocker,
		GVisorReady: func(context.Context) error { return errors.New("docker has no gVisor: run the install") }}
	refused := func(what string, handle http.HandlerFunc, req *http.Request) {
		t.Helper()
		recorder := httptest.NewRecorder()
		handle(recorder, req)
		if body := recorder.Body.String(); recorder.Code != http.StatusConflict ||
			!strings.Contains(body, `"`+codeGVisorNotReady+`"`) || !strings.Contains(body, "run the install") {
			t.Errorf("%s = %d %s, want 409 %s with what to run", what, recorder.Code, body, codeGVisorNotReady)
		}
	}
	refused("create", server.handleCreateLoop, httptest.NewRequest("POST", "/api/loops",
		strings.NewReader(`{"name":"briar","mission":"m","containment":"gvisor"}`)))
	edit := httptest.NewRequest("PATCH", "/api/loops/aster", strings.NewReader(`{"mission":"never saved","containment":"gvisor"}`))
	edit.SetPathValue("name", "aster")
	refused("edit", server.handlePatchLoop, edit)

	loops, err := db.Loops().List(ctx)
	if err != nil || len(loops) != 1 {
		t.Fatalf("there are %d loops (%v) after a refused create, want the one there was", len(loops), err)
	}
	if loops[0].Containment != store.ContainmentStandard || loops[0].Mission != "m" {
		t.Errorf("the refused edit left containment %q and mission %q, want the loop as it was", loops[0].Containment, loops[0].Mission)
	}
}
