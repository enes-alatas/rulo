package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/enes-alatas/rulo/internal/managementtoken"
	"github.com/enes-alatas/rulo/internal/store"
	"github.com/enes-alatas/rulo/internal/surface"
)

// surfaceEdit fills edit with a bot attached, rotated or detached: a
// Telegram bot token, or a Slack app's two tokens, nil for one not
// given and "" to detach. It is the control room's PATCH and the
// management MCP's set_loop_bot alike, so both make the same checks: one
// surface per loop (ADR-0029), a Slack app as one pair, and a live check
// of a token when its surface runs. A refusal never quotes a token: the
// Telegram client takes it out of its own errors.
func (server *Server) surfaceEdit(ctx context.Context, loopRecord *store.Loop, tgToken, slackApp, slackBot *string, edit *store.LoopEdit) *requestError {
	// One surface per loop (ADR-0029), judged on what the loop would
	// hold after this request and before any live call is made.
	slackGiven := slackApp != nil || slackBot != nil
	if slackGiven && (slackApp == nil || slackBot == nil) {
		return &requestError{status: http.StatusBadRequest,
			msg: "slack_app_token and slack_bot_token go together: one Slack app is one pair"}
	}
	holdsTelegram := loopRecord.TGBotToken != ""
	if tgToken != nil {
		holdsTelegram = strings.TrimSpace(*tgToken) != ""
	}
	holdsSlack := loopRecord.SlackBotToken != ""
	if slackGiven {
		holdsSlack = strings.TrimSpace(*slackBot) != "" || strings.TrimSpace(*slackApp) != ""
	}
	if holdsTelegram && holdsSlack {
		return oneSurface(loopRecord.Surface())
	}
	if slackGiven {
		identity, refusal := server.slackIdentity(ctx, loopRecord.ID, *slackApp, *slackBot)
		if refusal != nil {
			return refusal
		}
		edit.Slack = &identity
		// Detaching leaves no app in any of its rooms. Rotating keeps them,
		// as a replaced Telegram token keeps its groups.
		edit.ClearSlackRooms = identity.BotToken == ""
		// Detaching keeps the owner, for a re-attach in the same workspace.
		// An app from another workspace cannot reach them, so they go.
		edit.ClearSlackOwner = !server.ownerInTeam(ctx, loopRecord.OwnerSlackUserID, identity.TeamID)
	}
	if tgToken != nil {
		token := strings.TrimSpace(*tgToken)
		username := ""
		if telegram := server.Surfaces[store.SurfaceTelegram]; token != "" && telegram != nil {
			// A live call to api.telegram.org, which is why nothing read
			// before this point may be written back afterwards.
			identity, err := telegram.ValidateCredential(ctx, surface.Credential{Token: token})
			if err != nil {
				return &requestError{status: http.StatusBadRequest, msg: "telegram token rejected: " + err.Error()}
			}
			names, err := server.namesInUse(ctx)
			if err != nil {
				return &requestError{status: http.StatusInternalServerError, msg: err.Error()}
			}
			if refusal := names.botRefusal(identity.Name, loopRecord.ID); refusal != nil {
				return refusal
			}
			username = identity.Name
		}
		edit.TGBotToken, edit.TGBotUsername = &token, &username
		// A cleared token leaves no bot in any room. A replaced one keeps
		// them as they are: the groups are the same groups.
		edit.ClearTelegramRooms = token == ""
	}
	return nil
}

// setLoopBotIn is set_loop_bot's input: a loop, and a Telegram bot token
// or a Slack app's two tokens, or none of them to detach the loop's bot.
type setLoopBotIn struct {
	Loop             string `json:"loop" jsonschema:"the loop's name"`
	TelegramBotToken string `json:"telegram_bot_token,omitempty" jsonschema:"a Telegram bot token, from BotFather"`
	SlackAppToken    string `json:"slack_app_token,omitempty" jsonschema:"a Slack app-level token (xapp-), given with slack_bot_token"`
	SlackBotToken    string `json:"slack_bot_token,omitempty" jsonschema:"a Slack bot token (xoxb-), given with slack_app_token"`
}

// setLoopBotOut is what set_loop_bot answers: never a token (ADR-0067).
// Surface is "telegram", "slack" or "" for none, and Username the bot's
// public name on it.
type setLoopBotOut struct {
	Loop     string `json:"loop"`
	Surface  string `json:"surface"`
	Attached bool   `json:"attached"`
	Username string `json:"username,omitempty"`
}

// addCredentialsTools adds the tools the credentials scope opens.
func (server *Server) addCredentialsTools(mcpServer *mcp.Server, identity managementtoken.Identity) {
	mcp.AddTool(mcpServer, &mcp.Tool{
		Name: "set_loop_bot",
		Description: "Give a docker loop its chat bot, as the control room does: a Telegram bot token, or a " +
			"Slack app's slack_app_token and slack_bot_token together. Give none of them to detach the " +
			"loop's bot. A loop has one surface: detach one before giving the other. The answer says " +
			"which bot is attached, by its public name, and never carries a token; no tool reads one back.",
	}, server.setLoopBotTool(identity))
	server.addSecretTools(mcpServer, identity)
	mcp.AddTool(mcpServer, &mcp.Tool{
		Name: "set_loop_team",
		Description: "Move a docker loop into a team by the team's name, or out of its team with an empty " +
			"team, as the control room does. In a team the loop is in the team's home channel and holds " +
			"every connection the team holds; the answer names them. Refused for a bare or a cloud loop.",
	}, server.setLoopTeamTool(identity))
}

func (server *Server) setLoopBotTool(identity managementtoken.Identity) func(context.Context, *mcp.CallToolRequest, setLoopBotIn) (*mcp.CallToolResult, setLoopBotOut, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in setLoopBotIn) (*mcp.CallToolResult, setLoopBotOut, error) {
		called := time.Now()
		telegram := strings.TrimSpace(in.TelegramBotToken)
		slackApp, slackBot := strings.TrimSpace(in.SlackAppToken), strings.TrimSpace(in.SlackBotToken)
		// what this call carried, masked in the stored events whatever
		// becomes of it, a refused value included
		carried := map[string]string{}
		for name, value := range map[string]string{
			"tg_bot_token": telegram, "slack_app_token": slackApp, "slack_bot_token": slackBot} {
			if value != "" {
				carried[name] = value
			}
		}
		loopRecord, err := server.manageLoop(ctx, in.Loop)
		if err != nil {
			server.redactStoredSince(ctx, called, carried)
			return nil, setLoopBotOut{}, err
		}
		if refusal := manageDockerOnly(loopRecord); refusal != nil {
			server.redactStoredSince(ctx, called, carried)
			return nil, setLoopBotOut{}, refusal
		}
		var tgToken, appToken, botToken *string
		switch {
		case telegram != "" || slackApp != "" || slackBot != "":
			if telegram != "" {
				tgToken = &telegram
			}
			if slackApp != "" || slackBot != "" {
				appToken, botToken = &slackApp, &slackBot
			}
		case loopRecord.TGBotToken != "":
			tgToken = &telegram // detach: ""
		case loopRecord.SlackBotToken != "":
			appToken, botToken = &slackApp, &slackBot // detach: both ""
		default:
			return nil, setLoopBotOut{Loop: loopRecord.Name}, nil
		}
		edit := store.LoopEdit{}
		if refusal := server.surfaceEdit(ctx, loopRecord, tgToken, appToken, botToken, &edit); refusal != nil {
			server.redactStoredSince(ctx, called, carried)
			return nil, setLoopBotOut{}, errors.New(refusal.msg)
		}
		updated, err := server.Store.Loops().Edit(ctx, loopRecord.ID, edit)
		if onSurface := server.loopNotOnSurface(ctx, err); onSurface != nil {
			server.redactStoredSince(ctx, called, carried)
			return nil, setLoopBotOut{}, errors.New(onSurface.msg)
		}
		if err != nil {
			server.Log.Error("set_loop_bot", "loop", loopRecord.Name, "token", identity.Name, "err", err)
			server.redactStoredSince(ctx, called, carried)
			return nil, setLoopBotOut{}, errors.New("internal error: the bot was not stored; try again")
		}
		// The redactor learns the new token before anything else is
		// written, then masks it in what the calling turn already stored
		// (ADR-0067).
		server.secretsChanged(ctx)
		server.redactStoredSince(ctx, called, carried)
		server.Manager.UpdateLoop(updated)
		server.loopChanged(ctx, updated.ID)
		server.recordManageChange(ctx, identity, store.LoopChangeEdit, updated)
		out := setLoopBotOut{Loop: updated.Name, Surface: updated.Surface()}
		switch out.Surface {
		case store.SurfaceTelegram:
			out.Attached, out.Username = true, updated.TGBotUsername
		case store.SurfaceSlack:
			out.Attached, out.Username = true, updated.SlackBotName
		}
		server.Log.Info("loop bot set by a management token", "loop", updated.Name, "token", identity.Name, "surface", out.Surface)
		return nil, out, nil
	}
}

// manageDockerOnly refuses a configure or credentials tool on a loop that
// isn't a docker loop (ADR-0067): a bare loop runs as the
// operator's own user and can read the operator token, and a cloud
// loop's session reaches the claude.ai account.
func manageDockerOnly(loopRecord *store.Loop) error {
	switch loopRecord.Runtime {
	case store.RuntimeDocker:
		return nil
	case store.RuntimeBare:
		return errors.New("loop " + loopRecord.Name + " is a bare loop, which runs as the operator's own user; " +
			"a management token changes docker loops only, and a person sets this one in the control room")
	default:
		return errors.New("loop " + loopRecord.Name + " is a " + loopRecord.Runtime + " loop; " +
			"a management token changes docker loops only, and a person sets this one in the control room")
	}
}

// storedWindow is how far either side of a management tool call its
// masking reaches. The calling turn stores the call's tool_use with no
// order against the call: before it, by as long as the CLI takes to make
// it, or after it, when the actor is busy; and the model may restate a
// refused value in its next message.
const storedWindow = 10 * time.Minute

// redactStoredSince masks the values the call carried in the events stored
// from storedWindow before called, with every secret the redactor holds,
// and keeps masking them in what is written for storedWindow after now
// (ADR-0067). It outlives the caller's request: a client that drops once
// the store write lands must not leave the value unmasked. A failure is
// logged: the call's own work is done.
func (server *Server) redactStoredSince(ctx context.Context, called time.Time, also map[string]string) {
	if server.RedactStored == nil || len(also) == 0 {
		return
	}
	server.RedactStored(context.WithoutCancel(ctx), called.Add(-storedWindow).UnixMilli(), time.Now().Add(storedWindow), also)
}
