package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/enes-alatas/rulo/internal/managementtoken"
	"github.com/enes-alatas/rulo/internal/store"
)

// The credentials scope's connection tools (ADR-0067, #1915): create an
// env-var secret, give one a new value, and attach or detach any existing
// connection on a docker loop or a team. Each goes through the handler the
// control room's call goes through, as the token, so it is checked and
// stored as that call is, and its connection events record it, never with
// a value. No tool answers with a value, and a value a call carried is
// masked in the calling turn's stored events, a refused one included.

type createSecretIn struct {
	Name     string `json:"name" jsonschema:"the connection's name: 1 to 32 of a-z, 0-9 and '-'"`
	Variable string `json:"variable" jsonschema:"the environment variable a loop holding it gets, such as GH_TOKEN"`
	Value    string `json:"value" jsonschema:"the secret's value; no tool reads it back"`
	// PrivateTo is the docker loop the secret is private to and attached
	// to, "" for one the fleet shares and no loop holds yet.
	PrivateTo string `json:"private_to,omitempty" jsonschema:"a docker loop to make it private to and attach it to; leave out for a shared secret"`
}

type createSecretOut struct {
	Connection string `json:"connection"`
	Variable   string `json:"variable"`
	PrivateTo  string `json:"private_to"`
}

type setSecretIn struct {
	Name  string `json:"name" jsonschema:"the env-var connection's name"`
	Value string `json:"value" jsonschema:"its new value; no tool reads it back"`
}

type setSecretOut struct {
	Connection string `json:"connection"`
	// Changed is false when the value given is the one it held.
	Changed bool `json:"changed"`
}

type connectionPlaceIn struct {
	Connection string `json:"connection" jsonschema:"the connection's name, as list_connections gives it"`
	Loop       string `json:"loop,omitempty" jsonschema:"a docker loop's name; give this or team"`
	Team       string `json:"team,omitempty" jsonschema:"a team's name; give this or loop"`
}

type connectionPlaceOut struct {
	Connection string `json:"connection"`
	Loop       string `json:"loop,omitempty"`
	Team       string `json:"team,omitempty"`
	Attached   bool   `json:"attached"`
}

// addSecretTools adds the credentials scope's connection tools.
func (server *Server) addSecretTools(mcpServer *mcp.Server, identity managementtoken.Identity) {
	mcp.AddTool(mcpServer, &mcp.Tool{
		Name: "create_secret",
		Description: "Create a secret: an env-var connection with a name, the variable it sets and its value. " +
			"Give private_to to make it private to a docker loop and attach it there; leave it out for a " +
			"shared one, which attach_connection gives to loops or teams. The answer never carries the value.",
	}, server.createSecretTool(identity))
	mcp.AddTool(mcpServer, &mcp.Tool{
		Name: "set_secret",
		Description: "Give an env-var connection a new value, by its name. Every loop holding it starts a " +
			"fresh session with the new value at its next quiet boundary. A connection a bare or cloud loop " +
			"holds is refused. The answer never carries a value.",
	}, server.setSecretTool(identity))
	mcp.AddTool(mcpServer, &mcp.Tool{
		Name: "attach_connection",
		Description: "Attach an existing connection, by its name, to a docker loop or to a team. A team's " +
			"connection reaches every loop in it, so a team holding a bare or cloud loop is refused. " +
			"A private connection attaches only to its own loop.",
	}, server.connectionPlaceTool(identity, true))
	mcp.AddTool(mcpServer, &mcp.Tool{
		Name:        "detach_connection",
		Description: "Detach a connection, by its name, from a docker loop or from a team.",
	}, server.connectionPlaceTool(identity, false))
}

func (server *Server) createSecretTool(identity managementtoken.Identity) func(context.Context, *mcp.CallToolRequest, createSecretIn) (*mcp.CallToolResult, createSecretOut, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in createSecretIn) (*mcp.CallToolResult, createSecretOut, error) {
		called := time.Now()
		// masked in the stored events whatever becomes of the call
		defer server.redactStoredSince(ctx, called, carriedSecret(in.Value))
		name := strings.TrimSpace(in.Name)
		if name == "" {
			return nil, createSecretOut{}, errors.New("name the secret: a connection needs a name")
		}
		body := map[string]any{"name": name, "kind": store.ConnectionEnvVar,
			"config": store.ConnectionConfig{Env: strings.TrimSpace(in.Variable)}, "secret": in.Value}
		var owner *store.Loop
		if in.PrivateTo != "" {
			var err error
			if owner, err = server.manageLoop(ctx, in.PrivateTo); err != nil {
				return nil, createSecretOut{}, err
			}
			if refusal := manageDockerOnly(owner); refusal != nil {
				return nil, createSecretOut{}, refusal
			}
			body["owner_loop"] = owner.Name
		}
		status, answer := server.callAs(ctx, &caller{manager: &identity}, server.handleCreateConnection,
			http.MethodPost, "/api/connections", nil, body)
		if status != http.StatusCreated {
			return nil, createSecretOut{}, server.manageRefusal("create_secret", identity, status, answer)
		}
		out := createSecretOut{Connection: name, Variable: strings.TrimSpace(in.Variable)}
		if owner != nil {
			out.PrivateTo = owner.Name
			server.recordManageChange(ctx, identity, store.LoopChangeAttach, owner)
		}
		server.Log.Info("secret created by a management token", "connection", name, "token", identity.Name,
			"private_to", out.PrivateTo)
		return nil, out, nil
	}
}

func (server *Server) setSecretTool(identity managementtoken.Identity) func(context.Context, *mcp.CallToolRequest, setSecretIn) (*mcp.CallToolResult, setSecretOut, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in setSecretIn) (*mcp.CallToolResult, setSecretOut, error) {
		called := time.Now()
		defer server.redactStoredSince(ctx, called, carriedSecret(in.Value))
		name := strings.TrimSpace(in.Name)
		connection, err := server.Store.Connections().Get(ctx, name)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return nil, setSecretOut{}, fmt.Errorf("no connection is named %q; list_connections gives their names", name)
		case err != nil:
			server.Log.Error("set_secret: read the connection", "connection", name, "err", err)
			return nil, setSecretOut{}, errors.New("internal error; try again")
		case connection.Kind != store.ConnectionEnvVar:
			return nil, setSecretOut{}, errors.New("connection " + name + " is a " + connection.Kind +
				" connection; set_secret gives an env-var a new value, and a person changes this one in the control room")
		}
		// a bare loop runs its env as the operator: a token-chosen value
		// there is code on the host (ADR-0067)
		if refusal := server.manageDockerHolders(ctx, "connection "+name, connection.HolderIDs); refusal != nil {
			return nil, setSecretOut{}, refusal
		}
		changed := connection.Secret != in.Value
		status, answer := server.callAs(ctx, &caller{manager: &identity}, server.handleRotateConnection,
			http.MethodPut, "/api/connections/{name}/secret", map[string]string{"name": name}, map[string]string{"value": in.Value})
		if status != http.StatusOK {
			return nil, setSecretOut{}, server.manageRefusal("set_secret", identity, status, answer)
		}
		server.Log.Info("secret value set by a management token", "connection", name, "token", identity.Name, "changed", changed)
		return nil, setSecretOut{Connection: name, Changed: changed}, nil
	}
}

func (server *Server) connectionPlaceTool(identity managementtoken.Identity, attach bool) func(context.Context, *mcp.CallToolRequest, connectionPlaceIn) (*mcp.CallToolResult, connectionPlaceOut, error) {
	tool, action, method := "detach_connection", store.LoopChangeDetach, http.MethodDelete
	if attach {
		tool, action, method = "attach_connection", store.LoopChangeAttach, http.MethodPut
	}
	return func(ctx context.Context, _ *mcp.CallToolRequest, in connectionPlaceIn) (*mcp.CallToolResult, connectionPlaceOut, error) {
		name := strings.TrimSpace(in.Connection)
		loopName, teamName := strings.TrimSpace(in.Loop), strings.TrimSpace(in.Team)
		if (loopName == "") == (teamName == "") {
			return nil, connectionPlaceOut{}, errors.New("give a loop or a team, one of them")
		}
		who := &caller{manager: &identity}
		out := connectionPlaceOut{Connection: name, Attached: attach}
		if teamName != "" {
			if attach {
				if refusal := server.manageDockerTeam(ctx, teamName); refusal != nil {
					return nil, connectionPlaceOut{}, refusal
				}
			}
			status, answer := server.callAs(ctx, who, server.handleTeamConnection(attach), method,
				"/api/teams/{team}/connections/{connection}", map[string]string{"team": teamName, "connection": name}, nil)
			if status != http.StatusNoContent {
				return nil, connectionPlaceOut{}, server.manageRefusal(tool, identity, status, answer)
			}
			out.Team = teamName
			server.Log.Info("team connection changed by a management token", "connection", name, "team", teamName,
				"attached", attach, "token", identity.Name)
			return nil, out, nil
		}
		loopRecord, err := server.manageLoop(ctx, loopName)
		if err != nil {
			return nil, connectionPlaceOut{}, err
		}
		if refusal := manageDockerOnly(loopRecord); refusal != nil {
			return nil, connectionPlaceOut{}, refusal
		}
		status, answer := server.callAs(ctx, who, server.handleLoopConnection(attach), method,
			"/api/loops/{name}/connections/{connection}", map[string]string{"name": loopRecord.Name, "connection": name}, nil)
		if status != http.StatusNoContent {
			return nil, connectionPlaceOut{}, server.manageRefusal(tool, identity, status, answer)
		}
		server.recordManageChange(ctx, identity, action, loopRecord)
		out.Loop = loopRecord.Name
		server.Log.Info("loop connection changed by a management token", "connection", name, "loop", loopRecord.Name,
			"attached", attach, "token", identity.Name)
		return nil, out, nil
	}
}

// carriedSecret is a value a call carried, under the name it is masked as.
func carriedSecret(value string) map[string]string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return map[string]string{"secret": value}
}

// manageDockerTeam refuses attaching to a team that holds a loop a
// management token may not change: a team's connection reaches every loop
// in it, and an env-var on a bare loop is process configuration of a
// process that runs as the operator (ADR-0067). A team that does not
// exist is left to the handler to answer.
func (server *Server) manageDockerTeam(ctx context.Context, teamName string) error {
	team, err := server.Store.Teams().Get(ctx, teamName)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		server.Log.Error("management mcp: read a team", "team", teamName, "err", err)
		return errors.New("internal error; try again")
	}
	return server.manageDockerHolders(ctx, "team "+teamName, team.LoopIDs)
}

// manageDockerHolders refuses when any of loopIDs is not a docker loop,
// naming what, of subject, would reach it.
func (server *Server) manageDockerHolders(ctx context.Context, subject string, loopIDs []string) error {
	for _, id := range loopIDs {
		loopRecord, err := server.Store.Loops().Get(ctx, id)
		if err != nil {
			server.Log.Error("management mcp: read a holder", "loop", id, "err", err)
			return errors.New("internal error; try again")
		}
		if loopRecord.Runtime != store.RuntimeDocker {
			return errors.New(subject + " reaches loop " + loopRecord.Name + ", a " + loopRecord.Runtime +
				" loop; a management token changes what docker loops hold only, and a person makes this change in the control room")
		}
	}
	return nil
}
