package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/enes-alatas/rulo/internal/managementtoken"
	"github.com/enes-alatas/rulo/internal/store"
)

// The configure scope's tools (ADR-0067, #1912): create a loop, edit one,
// read its mission, create a team. Each goes through the handler the
// control room's call goes through, as the token, so it is checked, stored
// and recorded as that call is, and a mission edit rotates the loop's
// session as an edit from the control room does.
//
// A token with configure reaches every credential a loop it can rewrite
// holds (THREAT-MODEL.md), so its tools act on docker loops alone:
// create_loop makes one, on the hub's default image and limits and in no
// team, and update_loop and get_mission refuse a bare loop, which can read
// the operator token, and a cloud loop, whose session reaches the
// claude.ai account.
//
// None of them takes a containment: an agent never raises or lowers what a
// loop runs under (ADR-0077). get_loop shows it.

// configureSettings are the settings create_loop and update_loop take:
// a nil field is one the call leaves alone, or to the default on a
// create.
type configureSettings struct {
	Mission         *string  `json:"mission,omitempty" jsonschema:"the loop's mission: what it is for and how it works, every turn's prompt"`
	Model           *string  `json:"model,omitempty" jsonschema:"the model, or empty for the hub's default"`
	Effort          *string  `json:"effort,omitempty" jsonschema:"low, medium, high, xhigh or max, or empty for the model's default"`
	Pacing          *string  `json:"pacing,omitempty" jsonschema:"fixed, to wake every tick_interval_sec, or self, to pick its own next wake"`
	TickIntervalSec *int     `json:"tick_interval_sec,omitempty" jsonschema:"a fixed loop's tick, in seconds"`
	MinWakeSec      *int     `json:"min_wake_sec,omitempty" jsonschema:"the shortest wake a self-paced loop may ask for, in seconds"`
	MaxWakeSec      *int     `json:"max_wake_sec,omitempty" jsonschema:"the longest wake a self-paced loop may ask for, in seconds"`
	IdleTimeoutSec  *int     `json:"idle_timeout_sec,omitempty" jsonschema:"how long the loop's process stays up after a turn, in seconds"`
	DailyCapUSD     *float64 `json:"daily_cap_usd,omitempty" jsonschema:"the loop's own daily spend cap in USD, 0 for none"`
	ClaudeLogin     *string  `json:"claude_login,omitempty" jsonschema:"the Claude login it runs on, by name, or empty for the default"`
}

// fields names the settings the call gives, as the change record names
// them: never a value.
func (settings configureSettings) fields() []string {
	var fields []string
	for _, field := range []struct {
		name  string
		given bool
	}{
		{"mission", settings.Mission != nil}, {"model", settings.Model != nil}, {"effort", settings.Effort != nil},
		{"pacing", settings.Pacing != nil}, {"tick_interval_sec", settings.TickIntervalSec != nil},
		{"min_wake_sec", settings.MinWakeSec != nil}, {"max_wake_sec", settings.MaxWakeSec != nil},
		{"idle_timeout_sec", settings.IdleTimeoutSec != nil}, {"daily_cap_usd", settings.DailyCapUSD != nil},
		{"claude_login", settings.ClaudeLogin != nil},
	} {
		if field.given {
			fields = append(fields, field.name)
		}
	}
	return fields
}

type createLoopIn struct {
	Name string `json:"name" jsonschema:"the new loop's name: lowercase letters, digits and '-'"`
	configureSettings
}

type updateLoopIn struct {
	Name string `json:"name" jsonschema:"the loop's name, as list_loops gives it"`
	configureSettings
	FixedWakes *[]fixedWakeReq `json:"fixed_wakes,omitempty" jsonschema:"every time of day the hub wakes the loop at beside the wakes it asks for, at most 10; the list replaces the one it has, and an empty list clears it"`
}

type createLoopOut struct {
	Loop manageLoopView `json:"loop"`
	// Owner is where the loop's owner came from on each surface.
	Owner ownerChoice `json:"owner"`
}

type updateLoopOut struct {
	Loop manageLoopSettings `json:"loop"`
	// Rotation is what the edit did about the loop's session: none, queued
	// for a new mission, or no_session when it had none to end.
	Rotation string `json:"rotation"`
}

type getMissionOut struct {
	Name    string `json:"name"`
	Mission string `json:"mission"`
}

type createTeamIn struct {
	Name        string `json:"name" jsonschema:"the team's name; its home channel is made under the same name"`
	Description string `json:"description,omitempty" jsonschema:"one line on what the team is for"`
	ClaudeLogin string `json:"claude_login,omitempty" jsonschema:"the Claude login its docker loops run on when they name none, or empty for the hub's default"`
}

type createTeamOut struct {
	Team manageTeamView `json:"team"`
}

// addConfigureTools adds the tools the configure scope opens, which act
// as identity.
func (server *Server) addConfigureTools(mcpServer *mcp.Server, identity managementtoken.Identity) {
	mcp.AddTool(mcpServer, &mcp.Tool{
		Name: "create_loop",
		Description: "Create a docker loop with a name and a mission, on the hub's default image and limits " +
			"and in no team. It takes its first turn at once. Refused on a hub with no docker.",
	}, server.createLoopTool(identity))
	mcp.AddTool(mcpServer, &mcp.Tool{
		Name: "update_loop",
		Description: "Edit a docker loop's mission, model, effort, pacing, wake range, idle timeout, daily cap, " +
			"Claude login or fixed wake times, by its name; what you leave out stays. A new mission starts the loop on a " +
			"fresh session at its next quiet boundary. Refused for a bare or a cloud loop.",
	}, server.updateLoopTool(identity))
	mcp.AddTool(mcpServer, &mcp.Tool{
		Name:        "get_mission",
		Description: "Read a docker loop's mission, by its name. Refused for a bare or a cloud loop.",
	}, server.getMissionTool(identity))
	mcp.AddTool(mcpServer, &mcp.Tool{
		Name: "create_team",
		Description: "Create a team with a name, a description and a Claude login, and its home channel " +
			"under the team's name. It has no loops until a person, or a token with credentials, moves one in.",
	}, server.createTeamTool(identity))
}

func (server *Server) createLoopTool(identity managementtoken.Identity) func(context.Context, *mcp.CallToolRequest, createLoopIn) (*mcp.CallToolResult, createLoopOut, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in createLoopIn) (*mcp.CallToolResult, createLoopOut, error) {
		body := map[string]any{"name": in.Name, "runtime": store.RuntimeDocker}
		in.into(body)
		who := &caller{manager: &identity}
		status, answer := server.callAs(ctx, who, server.handleCreateLoop, http.MethodPost, "/api/loops", nil, body)
		if status != http.StatusCreated {
			return nil, createLoopOut{}, server.manageRefusal("create_loop", identity, status, answer)
		}
		loopRecord, err := server.manageLoop(ctx, strings.ToLower(strings.TrimSpace(in.Name)))
		if err != nil {
			return nil, createLoopOut{}, err
		}
		server.Log.Info("loop created by a management token", "loop", loopRecord.Name, "token", identity.Name)
		out := createLoopOut{Loop: server.manageView(ctx, loopRecord)}
		if who.owner != nil {
			out.Owner = *who.owner
		}
		return nil, out, nil
	}
}

func (server *Server) updateLoopTool(identity managementtoken.Identity) func(context.Context, *mcp.CallToolRequest, updateLoopIn) (*mcp.CallToolResult, updateLoopOut, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in updateLoopIn) (*mcp.CallToolResult, updateLoopOut, error) {
		loopRecord, err := server.configurableLoop(ctx, in.Name)
		if err != nil {
			return nil, updateLoopOut{}, err
		}
		fields := in.fields()
		if in.FixedWakes != nil {
			fields = append(fields, "fixed_wakes")
		}
		if len(fields) == 0 {
			return nil, updateLoopOut{}, errors.New("name at least one setting to change")
		}
		body := map[string]any{}
		in.into(body)
		if in.FixedWakes != nil {
			body["fixed_wakes"] = *in.FixedWakes
		}
		status, answer := server.callAs(ctx, &caller{manager: &identity}, server.handlePatchLoop, http.MethodPatch, "/api/loops/{name}",
			map[string]string{"name": loopRecord.Name}, body)
		if status != http.StatusOK {
			return nil, updateLoopOut{}, server.manageRefusal("update_loop", identity, status, answer)
		}
		var patched struct {
			Rotation string `json:"rotation"`
		}
		_ = json.Unmarshal(answer, &patched)
		err = server.Store.LoopChanges().Record(ctx, &store.LoopChange{At: time.Now().UnixMilli(), By: identity.Actor(),
			Action: store.LoopChangeEdit, LoopID: loopRecord.ID, LoopName: loopRecord.Name, Fields: fields})
		if err != nil {
			server.Log.Error("record loop change", "loop", loopRecord.Name, "action", store.LoopChangeEdit, "err", err)
		}
		server.Log.Info("loop edited by a management token", "loop", loopRecord.Name, "token", identity.Name,
			"fields", strings.Join(fields, ","))
		settings, err := server.loopSettings(ctx, loopRecord.Name)
		if err != nil {
			return nil, updateLoopOut{}, err
		}
		return nil, updateLoopOut{Loop: settings, Rotation: patched.Rotation}, nil
	}
}

func (server *Server) getMissionTool(identity managementtoken.Identity) func(context.Context, *mcp.CallToolRequest, manageLoopIn) (*mcp.CallToolResult, getMissionOut, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in manageLoopIn) (*mcp.CallToolResult, getMissionOut, error) {
		loopRecord, err := server.configurableLoop(ctx, in.Name)
		if err != nil {
			return nil, getMissionOut{}, err
		}
		return nil, getMissionOut{Name: loopRecord.Name, Mission: loopRecord.Mission}, nil
	}
}

func (server *Server) createTeamTool(identity managementtoken.Identity) func(context.Context, *mcp.CallToolRequest, createTeamIn) (*mcp.CallToolResult, createTeamOut, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in createTeamIn) (*mcp.CallToolResult, createTeamOut, error) {
		body := map[string]any{"name": in.Name, "description": in.Description, "claude_login": in.ClaudeLogin}
		status, answer := server.callAs(ctx, &caller{manager: &identity}, server.handleCreateTeam, http.MethodPost, "/api/teams", nil, body)
		if status != http.StatusCreated {
			return nil, createTeamOut{}, server.manageRefusal("create_team", identity, status, answer)
		}
		var created struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(answer, &created)
		team, err := server.Store.Teams().Get(ctx, created.Name)
		if err != nil {
			server.Log.Error("create_team: read the team back", "team", created.Name, "err", err)
			return nil, createTeamOut{}, errors.New("the team is made, but reading it back failed; list_teams shows it")
		}
		server.Log.Info("team created by a management token", "team", team.Name, "token", identity.Name)
		return nil, createTeamOut{Team: manageTeamView{Name: team.Name, Description: team.Description,
			HomeChannel: team.HomeChannel, ClaudeLogin: team.ClaudeLogin, Loops: []string{}}}, nil
	}
}

// into writes the settings given into a request body, under the API's
// names.
func (settings configureSettings) into(body map[string]any) {
	raw, _ := json.Marshal(settings)
	_ = json.Unmarshal(raw, &body)
}

// configurableLoop is the loop named name, or the tool error that says why
// configure can't touch it: it isn't there, or isn't a docker loop.
func (server *Server) configurableLoop(ctx context.Context, name string) (*store.Loop, error) {
	loopRecord, err := server.manageLoop(ctx, name)
	if err != nil {
		return nil, err
	}
	switch loopRecord.Runtime {
	case store.RuntimeDocker:
		return loopRecord, nil
	case store.RuntimeBare:
		return nil, fmt.Errorf("loop %s is a bare loop: it runs as the operator's own user and can read the operator token, "+
			"so a management token doesn't touch its mission or settings; a person does, from the control room", loopRecord.Name)
	default:
		return nil, fmt.Errorf("loop %s is a %s loop: its session reaches the claude.ai account it runs on, "+
			"so a management token doesn't touch its mission or settings; a person does, from the control room", loopRecord.Name, loopRecord.Runtime)
	}
}

// loopSettings is the loop named name as get_loop gives it.
func (server *Server) loopSettings(ctx context.Context, name string) (manageLoopSettings, error) {
	_, out, err := server.getLoopTool()(ctx, nil, manageLoopIn{Name: name})
	return out.Loop, err
}

// callAs runs handler on a request built from method, pattern, its path
// values and body, as who, a management token, and returns the status and
// body it answered. The request carries the caller's context, so a
// handler that records who made a change records the token.
func (server *Server) callAs(ctx context.Context, who *caller, handler http.HandlerFunc,
	method, pattern string, pathValues map[string]string, body any) (int, []byte) {
	encoded, _ := json.Marshal(body)
	path := pattern
	for key, value := range pathValues {
		path = strings.ReplaceAll(path, "{"+key+"}", value)
	}
	request, err := http.NewRequestWithContext(context.WithValue(ctx, callerKey{}, who),
		method, path, bytes.NewReader(encoded))
	if err != nil {
		return http.StatusInternalServerError, nil
	}
	request.Header.Set("Content-Type", "application/json")
	for key, value := range pathValues {
		request.SetPathValue(key, value)
	}
	answer := &answerBuffer{header: http.Header{}, status: http.StatusOK}
	handler(answer, request)
	return answer.status, answer.body.Bytes()
}

// manageRefusal is the tool error for a handler's refusal: the reason it
// gave, which names a setting and never a credential, or "internal error"
// for a server error, whose text is logged instead.
func (server *Server) manageRefusal(tool string, identity managementtoken.Identity, status int, answer []byte) error {
	var refusal struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(answer, &refusal)
	if status >= http.StatusInternalServerError || refusal.Error == "" {
		server.Log.Error(tool, "token", identity.Name, "status", status, "err", refusal.Error)
		return errors.New("internal error; try again")
	}
	return errors.New(refusal.Error)
}

// answerBuffer is the response a handler writes when a tool calls it.
type answerBuffer struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (answer *answerBuffer) Header() http.Header { return answer.header }

func (answer *answerBuffer) Write(data []byte) (int, error) { return answer.body.Write(data) }

func (answer *answerBuffer) WriteHeader(status int) { answer.status = status }

// Where a loop created with a token takes its owner from
// (ADR-0075).
const (
	// ownerFromToken is the user who minted the token.
	ownerFromToken = "token_owner"
	// ownerFromHub is the hub's earliest user with the owner role: the
	// create came with the operator token, or a token it minted, and
	// neither belongs to a user.
	ownerFromHub = "hub_owner"
)

// ownerChoice is the user a loop created with a token is owned by, and
// where that came from, for the tool's answer and the change record.
type ownerChoice struct {
	User string `json:"user"`
	From string `json:"from"`
	// Note says why the owner isn't the token's owner, "" when it is.
	Note string `json:"note,omitempty"`
}

// newLoopOwner is the user a new loop is owned by (ADR-0075): the user
// the create names; otherwise the signed-in user; otherwise the user who
// minted the management token it comes with; otherwise, for the operator
// token and a management token it minted, the hub's earliest user with the
// owner role, which the first start creates. A create with a token learns
// which, for create_loop's answer and the change record.
func (server *Server) newLoopOwner(ctx context.Context, named string) (*store.User, *requestError) {
	who, _ := ctx.Value(callerKey{}).(*caller)
	if named != "" {
		user, err := server.Store.Users().GetByName(ctx, named)
		if errors.Is(err, store.ErrNotFound) {
			return nil, &requestError{status: http.StatusBadRequest, code: codeUnknownUser, msg: "no user is named " + named}
		}
		if err != nil {
			return nil, &requestError{status: http.StatusInternalServerError, msg: err.Error()}
		}
		return user, nil
	}
	if who != nil && who.user != nil {
		return who.user, nil
	}
	var user *store.User
	from, note := ownerFromHub, "the operator token belongs to no user, so the loop's owner is the hub's earliest owner"
	if who != nil && who.manager != nil {
		note = "the token was minted with the operator token, which belongs to no user, so the loop's owner is the hub's earliest owner"
	}
	if who != nil && who.manager != nil && who.manager.OwnerUserID != "" {
		got, err := server.Store.Users().Get(ctx, who.manager.OwnerUserID)
		if err != nil {
			return nil, &requestError{status: http.StatusInternalServerError, msg: err.Error()}
		}
		user, from, note = got, ownerFromToken, ""
	}
	if user == nil {
		all, err := server.Store.Users().List(ctx)
		if err != nil {
			return nil, &requestError{status: http.StatusInternalServerError, msg: err.Error()}
		}
		for _, candidate := range all {
			if candidate.Role == store.RoleOwner && (user == nil || candidate.CreatedAt < user.CreatedAt) {
				user = candidate
			}
		}
		if user == nil {
			return nil, &requestError{status: http.StatusInternalServerError, msg: "the hub has no user with the owner role"}
		}
	}
	if who != nil {
		who.owner = &ownerChoice{User: user.Name, From: from, Note: note}
	}
	return user, nil
}
