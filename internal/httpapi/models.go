package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/enes-alatas/rulo/internal/loop"
	"github.com/enes-alatas/rulo/internal/store"
)

// The model list (#332): the family aliases and the operator's custom
// entries, each with what it runs as on this hub (ADR-0033). The list only
// feeds the dropdowns; a loop's model is whatever it was saved with.

func (server *Server) handleListModels(w http.ResponseWriter, r *http.Request) {
	view, err := server.Models.View(r.Context())
	if err != nil {
		server.jsonErr(w, 500, "%v", err)
		return
	}
	writeJSON(w, 200, view)
}

// codeModelListsOff is a read asked for while the operator has the model
// lists turned off.
const codeModelListsOff = "model_lists_off"

// handleReadModelList reads a Claude login's model list now, the default's
// when the body names none, and answers with the whole model list. A read
// that fails is no failure of the request: the login's entry says why,
// and keeps its last good list (ADR-0076).
func (server *Server) handleReadModelList(w http.ResponseWriter, r *http.Request) {
	var req claudeLoginReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		server.jsonErr(w, 400, "bad json: %v", err)
		return
	}
	if server.ModelLists == nil {
		server.jsonErrCode(w, 409, codeModelListsOff, "this hub keeps no model lists")
		return
	}
	login := loopLoginName(req.ClaudeLogin)
	_, err := server.ModelLists.Read(r.Context(), login)
	switch {
	case errors.Is(err, store.ErrNotFound):
		server.jsonErrCode(w, 400, codeClaudeLogin, "the hub holds no Claude login named %s", login)
		return
	case errors.Is(err, loop.ErrModelListsOff):
		server.jsonErrCode(w, 409, codeModelListsOff, "the model lists are turned off in Settings")
		return
	case err != nil:
		server.jsonErr(w, 500, "%v", err)
		return
	}
	server.handleListModels(w, r)
}

type customModelReq struct {
	Model string  `json:"model"`
	Label *string `json:"label"`
}

func (server *Server) handleAddCustomModel(w http.ResponseWriter, r *http.Request) {
	var req customModelReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		server.jsonErr(w, 400, "bad json: %v", err)
		return
	}
	label := ""
	if req.Label != nil {
		label = *req.Label
	}
	entry, err := server.Models.Add(r.Context(), req.Model, label)
	switch {
	case errors.Is(err, loop.ErrInvalidModel):
		server.jsonErr(w, 400, "%v", err)
	case errors.Is(err, store.ErrDuplicate):
		server.jsonErr(w, 409, "%s is already on the model list", req.Model)
	case err != nil:
		server.jsonErr(w, 500, "%v", err)
	default:
		writeJSON(w, 201, entry)
	}
}

func (server *Server) handlePatchCustomModel(w http.ResponseWriter, r *http.Request) {
	var req customModelReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		server.jsonErr(w, 400, "bad json: %v", err)
		return
	}
	if req.Model != "" {
		server.jsonErr(w, 400, "an entry's model cannot be edited: delete it and add another")
		return
	}
	if req.Label == nil {
		server.jsonErr(w, 400, "nothing to change: label is the one editable field")
		return
	}
	entry, err := server.Models.Relabel(r.Context(), r.PathValue("id"), *req.Label)
	switch {
	case errors.Is(err, loop.ErrInvalidModel):
		server.jsonErr(w, 400, "%v", err)
	case err != nil:
		server.storeErr(w, err, "custom model")
	default:
		writeJSON(w, 200, entry)
	}
}

func (server *Server) handleDeleteCustomModel(w http.ResponseWriter, r *http.Request) {
	err := server.Models.Delete(r.Context(), r.PathValue("id"))
	if err != nil {
		server.storeErr(w, err, "custom model")
		return
	}
	w.WriteHeader(204)
}
