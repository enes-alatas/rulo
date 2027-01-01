package httpapi

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/enes-alatas/rulo/internal/store"
)

// The read scope's tools beyond list_loops (ADR-0067, #1911): a loop's
// settings, the teams and the connections. Each answers what the ADR lists
// and nothing a turn wrote: no mission, message, turn, problem text, a
// connection's config or any credential. Where a read stands for a
// credential it says only whether one is set, plus a bot's public name.

type manageLoopSettings struct {
	Name    string `json:"name"`
	Runtime string `json:"runtime"`
	// Containment is what the loop was chosen to run under, standard or
	// gvisor, "" for a bare or cloud loop (ADR-0077).
	Containment string `json:"containment"`
	// Model is "" for the hub's default.
	Model string `json:"model"`
	// Effort is "" for the model's default.
	Effort string `json:"effort"`
	// Pacing is fixed or self; TickIntervalSec is a fixed loop's tick.
	Pacing          string `json:"pacing"`
	TickIntervalSec int    `json:"tick_interval_sec"`
	MinWakeSec      int    `json:"min_wake_sec"`
	MaxWakeSec      int    `json:"max_wake_sec"`
	IdleTimeoutSec  int    `json:"idle_timeout_sec"`
	// FixedWakes are the times the hub wakes the loop at beside its own.
	FixedWakes []store.FixedWake `json:"fixed_wakes"`
	// DailyCapUSD is 0 for no cap of the loop's own.
	DailyCapUSD float64 `json:"daily_cap_usd"`
	// ClaudeLogin is the login the loop names as its own, "" for none.
	ClaudeLogin string `json:"claude_login"`
	// Team is "" for none.
	Team        string             `json:"team"`
	Connections []manageHeldConn   `json:"connections"`
	Chat        manageChatSurfaces `json:"chat"`
}

// manageHeldConn is a connection a loop holds, attached to it or to its
// team: by name and kind alone.
type manageHeldConn struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
}

type manageChatSurfaces struct {
	Telegram manageChatBot `json:"telegram"`
	Slack    manageChatBot `json:"slack"`
}

// manageChatBot is whether a loop has a bot on a surface, and the bot's
// public name when it has.
type manageChatBot struct {
	Attached bool   `json:"attached"`
	Username string `json:"username,omitempty"`
}

type getLoopOut struct {
	Loop manageLoopSettings `json:"loop"`
}

type manageTeamView struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// HomeChannel is "" for a team with none.
	HomeChannel string `json:"home_channel"`
	// ClaudeLogin is the login the team's contained loops run on when they
	// name none, "" for the hub's default.
	ClaudeLogin string   `json:"claude_login"`
	Loops       []string `json:"loops"`
}

type listTeamsOut struct {
	Teams []manageTeamView `json:"teams"`
}

type manageConnectionView struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	// PrivateTo is the loop a private connection belongs to, "" for one the
	// fleet shares.
	PrivateTo string `json:"private_to"`
	// Loops are every loop that holds it, directly or through a team.
	Loops []string `json:"loops"`
	// Teams are the teams it is attached to as a whole.
	Teams []string `json:"teams"`
}

type listConnectionsOut struct {
	Connections []manageConnectionView `json:"connections"`
}

type listTeamsIn struct{}

type listConnectionsIn struct{}

func (server *Server) addGetLoop(mcpServer *mcp.Server) {
	mcp.AddTool(mcpServer, &mcp.Tool{
		Name: "get_loop",
		Description: "A loop's settings, by its name: runtime, containment, model, effort, pacing, wake range, " +
			"fixed wake times, idle timeout, daily cap, Claude login and team; the connections it holds, by name and " +
			"kind; and for Telegram and Slack whether it has a bot, with the bot's public name. " +
			"No mission, message or credential.",
	}, server.getLoopTool())
}

func (server *Server) addListTeams(mcpServer *mcp.Server) {
	mcp.AddTool(mcpServer, &mcp.Tool{
		Name: "list_teams",
		Description: "List the hub's teams: each one's name, description, home channel, Claude " +
			"login and loops.",
	}, server.listTeamsTool())
}

func (server *Server) addListConnections(mcpServer *mcp.Server) {
	mcp.AddTool(mcpServer, &mcp.Tool{
		Name: "list_connections",
		Description: "List the hub's connections that aren't revoked: each one's name and kind, " +
			"the loop it is private to (none for a shared one), every loop that holds it, directly " +
			"or through a team, and the teams it is attached to. No config or credential.",
	}, server.listConnectionsTool())
}

func (server *Server) getLoopTool() func(context.Context, *mcp.CallToolRequest, manageLoopIn) (*mcp.CallToolResult, getLoopOut, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in manageLoopIn) (*mcp.CallToolResult, getLoopOut, error) {
		loopRecord, err := server.manageLoop(ctx, in.Name)
		if err != nil {
			return nil, getLoopOut{}, err
		}
		held, err := server.Store.Connections().ListByLoop(ctx, loopRecord.ID)
		if err != nil {
			server.Log.Error("get_loop: the loop's connections", "loop", loopRecord.Name, "err", err)
			return nil, getLoopOut{}, errors.New("internal error; try again")
		}
		settings := manageLoopSettings{
			Name: loopRecord.Name, Runtime: loopRecord.Runtime, Containment: loopRecord.Containment, Model: loopRecord.Model, Effort: loopRecord.Effort,
			Pacing: loopRecord.Pacing, TickIntervalSec: loopRecord.TickIntervalSec,
			MinWakeSec: loopRecord.MinWakeSec, MaxWakeSec: loopRecord.MaxWakeSec, IdleTimeoutSec: loopRecord.IdleTimeoutSec,
			FixedWakes: loopRecord.FixedWakes, DailyCapUSD: loopRecord.DailyCapUSD, ClaudeLogin: loopRecord.ClaudeLogin, Team: loopRecord.Team,
			Connections: make([]manageHeldConn, 0, len(held)),
			Chat: manageChatSurfaces{
				Telegram: manageChatBot{Attached: loopRecord.TGBotToken != ""},
				Slack:    manageChatBot{Attached: loopRecord.SlackBotToken != ""},
			},
		}
		if settings.Chat.Telegram.Attached {
			settings.Chat.Telegram.Username = loopRecord.TGBotUsername
		}
		if settings.Chat.Slack.Attached {
			settings.Chat.Slack.Username = loopRecord.SlackBotName
		}
		for _, connection := range held {
			settings.Connections = append(settings.Connections, manageHeldConn{Name: connection.Name, Kind: connection.Kind})
		}
		return nil, getLoopOut{Loop: settings}, nil
	}
}

func (server *Server) listTeamsTool() func(context.Context, *mcp.CallToolRequest, listTeamsIn) (*mcp.CallToolResult, listTeamsOut, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, _ listTeamsIn) (*mcp.CallToolResult, listTeamsOut, error) {
		teams, err := server.Store.Teams().List(ctx)
		if err != nil {
			server.Log.Error("list_teams", "err", err)
			return nil, listTeamsOut{}, errors.New("internal error; try again")
		}
		names, err := server.loopNames(ctx)
		if err != nil {
			server.Log.Error("list_teams: the loops", "err", err)
			return nil, listTeamsOut{}, errors.New("internal error; try again")
		}
		out := listTeamsOut{Teams: make([]manageTeamView, 0, len(teams))}
		for _, team := range teams {
			out.Teams = append(out.Teams, manageTeamView{Name: team.Name, Description: team.Description,
				HomeChannel: team.HomeChannel, ClaudeLogin: team.ClaudeLogin, Loops: namesOf(names, team.LoopIDs)})
		}
		return nil, out, nil
	}
}

func (server *Server) listConnectionsTool() func(context.Context, *mcp.CallToolRequest, listConnectionsIn) (*mcp.CallToolResult, listConnectionsOut, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, _ listConnectionsIn) (*mcp.CallToolResult, listConnectionsOut, error) {
		connections, err := server.Store.Connections().List(ctx)
		if err != nil {
			server.Log.Error("list_connections", "err", err)
			return nil, listConnectionsOut{}, errors.New("internal error; try again")
		}
		names, err := server.loopNames(ctx)
		if err != nil {
			server.Log.Error("list_connections: the loops", "err", err)
			return nil, listConnectionsOut{}, errors.New("internal error; try again")
		}
		out := listConnectionsOut{Connections: []manageConnectionView{}}
		for _, connection := range connections {
			if connection.RevokedAt != 0 {
				continue
			}
			view := manageConnectionView{Name: connection.Name, Kind: connection.Kind,
				Loops: namesOf(names, connection.HolderIDs), Teams: append([]string{}, connection.Teams...)}
			if connection.OwnerLoopID != "" {
				view.PrivateTo = names[connection.OwnerLoopID]
			}
			out.Connections = append(out.Connections, view)
		}
		return nil, out, nil
	}
}
