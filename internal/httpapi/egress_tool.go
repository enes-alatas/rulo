package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/enes-alatas/rulo/internal/egress"
	"github.com/enes-alatas/rulo/internal/store"
)

// askEgressTool is request_egress_host as a loop's tool list carries it. A
// client drops the body of a refused CONNECT, so over HTTPS a loop never
// reads the proxy's own sentence: the description names what it sees
// instead (#2044). Every docker loop pays for these words on every turn.
var askEgressTool = &mcp.Tool{
	Name: egress.AskTool,
	Description: "Ask for a host your workstation's egress allowlist doesn't hold. The sign of one " +
		"is a 403 from the proxy: curl and git say \"CONNECT tunnel failed, response 403\", Python " +
		"\"Tunnel connection failed: 403 Forbidden\". An admin decides, and asking opens nothing by " +
		"itself. Call once for each host.",
}

type askEgressIn struct {
	Host   string `json:"host" jsonschema:"one exact host name, such as pkg.example.com: no URL, IP address or wildcard"`
	Port   int    `json:"port,omitempty" jsonschema:"the one port you need; omit for 80 and 443"`
	Reason string `json:"reason" jsonschema:"what you need the host for, in a sentence the admin reads, at most 300 characters"`
}

type askEgressOut struct {
	// Outcome is an egressAskAnswer's, but for egressAskRefused, which is a
	// tool error.
	Outcome string `json:"outcome"`
	Host    string `json:"host"`
	// Next is what the loop does about it: wait, retry or stop asking.
	Next string `json:"next"`
}

// egressHolds reports whether the egress wall holds the loop, so that it
// has hosts to ask for.
func (server *Server) egressHolds(asking *store.Loop) bool {
	return asking.Runtime == store.RuntimeDocker && server.Egress != nil && server.Egress.EgressEnabled()
}

// requestEgressHost is the request_egress_host tool for caller.
func (server *Server) requestEgressHost(caller *store.Loop) func(context.Context, *mcp.CallToolRequest, askEgressIn) (*mcp.CallToolResult, askEgressOut, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in askEgressIn) (*mcp.CallToolResult, askEgressOut, error) {
		host := in.Host
		if in.Port != 0 {
			host += ":" + strconv.Itoa(in.Port)
		}
		answers, refusal := server.askEgress(ctx, caller, []string{host}, in.Reason)
		if refusal != nil {
			if refusal.status == http.StatusInternalServerError {
				server.Log.Error("request_egress_host", "loop", caller.Name, "err", refusal.msg)
				return nil, askEgressOut{}, errors.New("internal error; try again")
			}
			return nil, askEgressOut{}, errors.New(refusal.msg)
		}
		answer := answers[0]
		if answer.Outcome == egressAskRefused {
			// an error, as send_message's refusals are, so the loop corrects it
			return nil, askEgressOut{}, fmt.Errorf("refused, and nothing was asked: %s", answer.Reason)
		}
		return nil, askEgressOut{Outcome: answer.Outcome, Host: answer.Host, Next: nextAfterAsk(answer, server.egressRequestLink(answer.Request))}, nil
	}
}

// egressRequestLink is the page where an admin decides the request, or ""
// on a hub started without --public-url.
func (server *Server) egressRequestLink(id string) string {
	if server.PublicURL == "" {
		return ""
	}
	return server.PublicURL + "/egress-requests/" + id
}

// nextAfterAsk tells a loop what to do about the answer to its ask. link is
// the request's page, "" when the hub can't name it.
func nextAfterAsk(answer egressAskAnswer, link string) string {
	pending := "An admin decides, in the control room under Settings → Egress. Tell your owner so with send_message, "
	if link != "" {
		pending = "The request is at " + link + " and an admin decides there. Send your owner that link with send_message, "
	}
	pending += "naming the host and why you need it. The host stays closed until it is allowed: " +
		"carry on with what doesn't need it. You are woken with the decision, so don't ask again."
	switch answer.Outcome {
	case store.EgressAskCreated:
		return pending
	case store.EgressAskJoined:
		return "You or a teammate already asked for this, and it is still waiting. " + pending
	case egressAskAllowed:
		return "Your allowlist already holds this host and port. Try it again: a host just added takes a few " +
			"seconds. If it still fails, the cause is not the allowlist, or you are using another port."
	case store.EgressAskRejectedBefore:
		said := "An admin rejected this for you"
		if answer.Note != "" {
			said += fmt.Sprintf(", with the note %q", answer.Note)
		}
		return said + ". Don't ask again: do without the host, or tell your owner if you can't."
	case store.EgressAskTooManyPending:
		return fmt.Sprintf("You have %d requests waiting for an admin, the most a loop may have, so this one was "+
			"not made. Ask again once one of them is decided.", store.MaxPendingEgressRequests)
	}
	return ""
}
