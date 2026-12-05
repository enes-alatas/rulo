package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/enes-alatas/rulo/internal/bus"
	"github.com/enes-alatas/rulo/internal/roomtext"
	"github.com/enes-alatas/rulo/internal/store"
	"github.com/enes-alatas/rulo/internal/surface"
)

// The Slack half of the control-room contract posted on #230: a loop is
// given a Slack app by pasting its two tokens, and the codes below are what
// the attach form keys its messages on.
const (
	codeSurfaceInUse          = "surface_in_use"
	codeSlackBotTokenRejected = "slack_bot_token_rejected"
	codeSlackAppTokenRejected = "slack_app_token_rejected"
	codeSlackWorkspace        = "slack_workspace_mismatch"
)

// requestError is a refusal a helper decided on and its handler sends.
type requestError struct {
	status int
	code   string
	msg    string
}

func (server *Server) refuse(w http.ResponseWriter, refusal *requestError) {
	if refusal.code == "" {
		server.jsonErr(w, refusal.status, "%s", refusal.msg)
		return
	}
	server.jsonErrCode(w, refusal.status, refusal.code, "%s", refusal.msg)
}

// oneSurface refuses a request that would leave a loop on two surfaces
// (ADR-0029). current is the surface the loop is on now, "" when the
// request itself names both.
func oneSurface(current string) *requestError {
	if current == "" {
		return &requestError{status: http.StatusBadRequest,
			msg: "a loop has one surface: send a Telegram bot token or a Slack app's tokens, not both"}
	}
	return &requestError{status: http.StatusConflict, code: codeSurfaceInUse,
		msg: "a loop has one surface, and this one is on " + current + ": detach it first"}
}

// slackIdentity turns a request's pair of Slack tokens into the identity to
// store for loopID. Two empty tokens detach the app, and come back as the
// zero identity. The tokens travel together: one Slack app is one pair.
func (server *Server) slackIdentity(ctx context.Context, loopID, appToken, botToken string) (store.SlackIdentity, *requestError) {
	appToken, botToken = strings.TrimSpace(appToken), strings.TrimSpace(botToken)
	if appToken == "" && botToken == "" {
		return store.SlackIdentity{}, nil
	}
	if appToken == "" || botToken == "" {
		return store.SlackIdentity{}, &requestError{status: http.StatusBadRequest,
			msg: "slack_app_token and slack_bot_token go together: one Slack app is one pair"}
	}
	identity := store.SlackIdentity{AppToken: appToken, BotToken: botToken}
	slack := server.Surfaces[store.SurfaceSlack]
	if slack == nil {
		// A hub running without the Slack surface stores the pair as given,
		// as it does a Telegram token with no Telegram surface.
		return identity, nil
	}
	// Live calls to Slack, which is why the handlers write through
	// LoopEdit rather than a copy read before them (#164).
	named, err := slack.ValidateCredential(ctx, surface.Credential{Token: botToken, AppToken: appToken})
	switch surface.RejectedPart(err) {
	case surface.PartToken:
		return identity, &requestError{status: http.StatusBadRequest, code: codeSlackBotTokenRejected,
			msg: "slack bot token rejected: " + err.Error()}
	case surface.PartAppToken:
		return identity, &requestError{status: http.StatusBadRequest, code: codeSlackAppTokenRejected,
			msg: "slack app-level token rejected: " + err.Error()}
	}
	if err != nil {
		return identity, &requestError{status: http.StatusBadGateway, msg: "slack did not answer: " + err.Error()}
	}
	// A channel a room mirrors lives in one workspace, and any two loops
	// may share a channel, so a hub's Slack loops share one (#230).
	loops, err := server.Store.Loops().List(ctx)
	if err != nil {
		return identity, &requestError{status: http.StatusInternalServerError, msg: err.Error()}
	}
	for _, other := range loops {
		if other.ID != loopID && other.SlackTeamID != "" && other.SlackTeamID != named.TeamID {
			return identity, &requestError{status: http.StatusConflict, code: codeSlackWorkspace,
				msg: "this hub's Slack loops are in workspace " + describeTeam(other.SlackTeamName, other.SlackTeamID) +
					", and this app is in " + describeTeam(named.TeamName, named.TeamID)}
		}
	}
	identity.BotUserID, identity.BotName = named.UserID, named.Name
	identity.TeamID, identity.TeamName = named.TeamID, named.TeamName
	return identity, nil
}

// describeTeam names a Slack workspace in a refusal. The name and the id are
// Slack's, set by whoever runs the workspace, so they go in plain (#959).
func describeTeam(name, id string) string {
	if name == "" {
		return roomtext.Plain(id)
	}
	return roomtext.Plain(name) + " (" + roomtext.Plain(id) + ")"
}

// handleSlackStatus reports a loop's Slack app and what the surface is doing
// with it, in the shape posted on #230.
func (server *Server) handleSlackStatus(w http.ResponseWriter, r *http.Request) {
	loopRecord := server.loopByName(w, r)
	if loopRecord == nil {
		return
	}
	status := map[string]any{
		"configured":  loopRecord.SlackBotToken != "",
		"bot_user_id": loopRecord.SlackBotUserID,
		"bot_name":    loopRecord.SlackBotName,
		"team_id":     loopRecord.SlackTeamID,
		"team_name":   loopRecord.SlackTeamName,
	}
	if slack := server.Surfaces[store.SurfaceSlack]; slack != nil {
		status["bridge"] = slack.Status(loopRecord.ID)
	}
	writeJSON(w, http.StatusOK, status)
}

// --- Slack senders: the allowlist (#230), which a link joins (ADR-0051) ---

func (server *Server) handleListSlackSenders(w http.ResponseWriter, r *http.Request) {
	senders, err := server.Store.SlackSenders().List(r.Context())
	if err != nil {
		server.jsonErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	if senders == nil {
		senders = []*store.SlackSender{}
	}
	if !seesPairCodes(callerOf(r)) {
		for _, sender := range senders {
			sender.PairCode = ""
		}
	}
	linked, err := server.Store.UserLinks().LinkedUsers(r.Context())
	if err != nil {
		server.jsonErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	views := make([]slackSenderView, 0, len(senders))
	for _, sender := range senders {
		views = append(views, slackSenderView{sender, linked[store.SlackPerson(sender.SlackUserID)]})
	}
	writeJSON(w, http.StatusOK, views)
}

func (server *Server) handleSlackSenderStatus(status string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sender, err := server.setSlackSenderStatus(r.Context(), r.PathValue("id"), status)
		if err != nil {
			server.storeErr(w, err, "sender")
			return
		}
		writeJSON(w, http.StatusOK, sender)
	}
}

// setSlackSenderStatus sets a Slack sender's status and tells the control
// room. Only an allowed sender may own a loop, so one who is not allowed
// any more owns none.
func (server *Server) setSlackSenderStatus(ctx context.Context, id, status string) (*store.SlackSender, error) {
	if err := server.Store.SlackSenders().SetStatus(ctx, id, status, time.Now().UnixMilli()); err != nil {
		return nil, err
	}
	sender, err := server.Store.SlackSenders().Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if status != store.SenderAllowed {
		server.disownLoopsOfSlackUser(ctx, id)
	}
	server.Bus.Publish(bus.Item{Kind: bus.KindAccess, Payload: sender.Frame()})
	return sender, nil
}

func (server *Server) handleDeleteSlackSender(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := server.Store.SlackSenders().Delete(r.Context(), id); err != nil {
		server.jsonErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	server.disownLoopsOfSlackUser(r.Context(), id)
	server.Bus.Publish(bus.Item{Kind: bus.KindAccess, Payload: map[string]any{"deleted": id, "surface": store.SurfaceSlack}})
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (server *Server) disownLoopsOfSlackUser(ctx context.Context, slackUserID string) {
	loops, err := server.Store.Loops().List(ctx)
	if err != nil {
		return
	}
	for _, loopRecord := range loops {
		if loopRecord.OwnerSlackUserID != slackUserID {
			continue
		}
		if err := server.Store.Loops().SetSlackOwner(ctx, loopRecord.ID, "", "", time.Now().UnixMilli()); err != nil {
			server.Log.Error("disown loop", "loop", loopRecord.Name, "err", err)
		}
	}
}

// ownerInTeam reports whether a loop's Slack owner can stay with an app in
// team: there is no owner, no team (a detach), or the owner is a sender there.
func (server *Server) ownerInTeam(ctx context.Context, ownerSlackUserID, team string) bool {
	if ownerSlackUserID == "" || team == "" {
		return true
	}
	sender, err := server.Store.SlackSenders().Get(ctx, ownerSlackUserID)
	return err == nil && sender.TeamID == team
}

// putSlackOwner sets a Slack loop's owner: an allowed Slack sender in the
// loop's workspace. It answers the refusal, or nil once the owner is
// stored.
func (server *Server) putSlackOwner(ctx context.Context, loopRecord *store.Loop, slackUserID string) *requestError {
	sender, err := server.Store.SlackSenders().Get(ctx, slackUserID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && sender.Status != store.SenderAllowed) {
		return &requestError{status: http.StatusBadRequest, msg: "owner must be an allowed slack sender"}
	} else if err != nil {
		return &requestError{status: http.StatusInternalServerError, msg: err.Error()}
	}
	if loopRecord.SlackTeamID != "" && sender.TeamID != loopRecord.SlackTeamID {
		return &requestError{status: http.StatusBadRequest, msg: "owner must be in the loop's slack workspace"}
	}
	if loopRecord.OwnerSlackUserID == slackUserID {
		return nil
	}
	loopRecord.OwnerSlackUserID, loopRecord.OwnerSlackDMChannel = slackUserID, ""
	loopRecord.UpdatedAt = time.Now().UnixMilli()
	if err := server.Store.Loops().SetSlackOwner(ctx, loopRecord.ID, slackUserID, "", loopRecord.UpdatedAt); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return &requestError{status: http.StatusNotFound, msg: "loop not found"}
		}
		return &requestError{status: http.StatusInternalServerError, msg: err.Error()}
	}
	return nil
}

// refusalf is a refusal whose message fills in format as the room shows
// it.
func refusalf(status int, code, format string, args ...any) *requestError {
	return &requestError{status, code, roomSentence(format, args...)}
}
