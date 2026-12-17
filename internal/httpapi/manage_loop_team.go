package httpapi

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/enes-alatas/rulo/internal/managementtoken"
	"github.com/enes-alatas/rulo/internal/store"
)

// setLoopTeamIn is set_loop_team's input: a loop, and the team to move it
// into, or "" to take it out of its team.
type setLoopTeamIn struct {
	Loop string `json:"loop" jsonschema:"the loop's name"`
	Team string `json:"team" jsonschema:"the team to move the loop into, or empty to take it out of its team"`
}

// setLoopTeamOut is what set_loop_team answers: the loop's settings after
// the move, as get_loop gives them, so the connections it now holds
// through its team are named.
type setLoopTeamOut struct {
	Loop manageLoopSettings `json:"loop"`
}

// setLoopTeamTool moves a docker loop into a team or out of one through
// the control room's own edit, so the move makes its checks, puts the loop
// in the team's channels and tells it of the connections it gained or
// lost. It is a credentials tool, since a team gives its loops every
// connection it holds (ADR-0067).
func (server *Server) setLoopTeamTool(identity managementtoken.Identity) func(context.Context, *mcp.CallToolRequest, setLoopTeamIn) (*mcp.CallToolResult, setLoopTeamOut, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in setLoopTeamIn) (*mcp.CallToolResult, setLoopTeamOut, error) {
		loopRecord, err := server.manageLoop(ctx, strings.TrimSpace(in.Loop))
		if err != nil {
			return nil, setLoopTeamOut{}, err
		}
		if refusal := manageDockerOnly(loopRecord); refusal != nil {
			return nil, setLoopTeamOut{}, refusal
		}
		team := strings.TrimSpace(in.Team)
		status, answer := server.callAs(ctx, &caller{manager: &identity}, server.handlePatchLoop, http.MethodPatch, "/api/loops/{name}",
			map[string]string{"name": loopRecord.Name}, map[string]any{"team": team})
		if status != http.StatusOK {
			return nil, setLoopTeamOut{}, server.manageRefusal("set_loop_team", identity, status, answer)
		}
		err = server.Store.LoopChanges().Record(ctx, &store.LoopChange{At: time.Now().UnixMilli(), By: identity.Actor(),
			Action: store.LoopChangeEdit, LoopID: loopRecord.ID, LoopName: loopRecord.Name, Fields: []string{"team"}})
		if err != nil {
			server.Log.Error("record loop change", "loop", loopRecord.Name, "action", store.LoopChangeEdit, "err", err)
		}
		server.Log.Info("loop moved by a management token", "loop", loopRecord.Name, "token", identity.Name,
			"from", loopRecord.Team, "to", team)
		settings, err := server.loopSettings(ctx, loopRecord.Name)
		if err != nil {
			return nil, setLoopTeamOut{}, err
		}
		return nil, setLoopTeamOut{Loop: settings}, nil
	}
}
