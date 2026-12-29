package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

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
	Description: "Ask for hosts your workstation's egress allowlist doesn't hold. The sign of one " +
		"is a 403 from the proxy: curl and git say \"CONNECT tunnel failed, response 403\", Python " +
		"\"Tunnel connection failed: 403 Forbidden\". An admin decides, and asking opens nothing by " +
		"itself. Name every host one piece of work needs in one call, so the admin decides them together. To change " +
		"a request that still waits, name it in request.",
}

type askEgressIn struct {
	Hosts  []string `json:"hosts" jsonschema:"up to 10 exact host names, each host for ports 80 and 443 or host:port for one other, such as pkg.example.com or db.example.com:5432: no URL, IP address or wildcard"`
	Reason string   `json:"reason,omitempty" jsonschema:"what you need the hosts for, in a sentence the admin reads, at most 300 characters; omit only to take a request back"`
	// Request is what makes the call a change.
	Request string `json:"request,omitempty" jsonschema:"id of your waiting request to change, as an answer gave it: hosts and reason replace what you asked for in it, and an empty hosts takes it back; omit for a new ask"`
}

type askEgressOut struct {
	Hosts []askedEgressHost `json:"hosts"`
	// Next is what the loop does about them: wait, retry or stop asking.
	Next string `json:"next"`
}

// askedEgressHost is what the ask for one host came to.
type askedEgressHost struct {
	Host string `json:"host"`
	// Outcome is an egressAskAnswer's, but for egressAskRefused, which is a
	// tool error.
	Outcome string `json:"outcome"`
	// Request is the id a later call changes the request by.
	Request string `json:"request,omitempty"`
}

// egressHolds reports whether the egress wall holds the loop, so that it
// has hosts to ask for.
func (server *Server) egressHolds(asking *store.Loop) bool {
	return asking.Runtime == store.RuntimeDocker && server.Egress != nil && server.Egress.EgressEnabled()
}

// requestEgressHost is the request_egress_host tool for caller.
func (server *Server) requestEgressHost(caller *store.Loop) func(context.Context, *mcp.CallToolRequest, askEgressIn) (*mcp.CallToolResult, askEgressOut, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in askEgressIn) (*mcp.CallToolResult, askEgressOut, error) {
		answers, refusal := server.askEgress(ctx, caller, egressAskReq(in))
		if refusal != nil {
			if refusal.status == http.StatusInternalServerError {
				server.Log.Error("request_egress_host", "loop", caller.Name, "err", refusal.msg)
				return nil, askEgressOut{}, errors.New("internal error; try again")
			}
			return nil, askEgressOut{}, errors.New(refusal.msg)
		}
		if refused := refusedEgressHosts(answers); refused != "" {
			// an error, as send_message's refusals are, so the loop corrects it
			nothing := "nothing was asked: "
			if in.Request != "" {
				nothing = "nothing changed: "
			}
			return nil, askEgressOut{}, errors.New("refused, and " + nothing + refused)
		}
		out := askEgressOut{Next: nextAfterAsk(answers, server.egressRequestLink)}
		for _, answer := range answers {
			out.Hosts = append(out.Hosts, askedEgressHost{Host: answer.Host, Outcome: answer.Outcome, Request: answer.Request})
		}
		return nil, out, nil
	}
}

// refusedEgressHosts is every host the hub refused and why, or "" when it
// refused none.
func refusedEgressHosts(answers []egressAskAnswer) string {
	var refused []string
	for _, answer := range answers {
		switch {
		case answer.Outcome != egressAskRefused:
		case answer.Host == "": // the ask as a whole
			refused = append(refused, answer.Reason)
		default:
			refused = append(refused, fmt.Sprintf("%q: %s", answer.Host, answer.Reason))
		}
	}
	return strings.Join(refused, "; ")
}

// egressRequestLink is the page where an admin decides the request, or ""
// on a hub started without --public-url.
func (server *Server) egressRequestLink(id string) string {
	if server.PublicURL == "" {
		return ""
	}
	return server.PublicURL + "/egress-requests/" + id
}

// nextAfterAsk tells a loop what to do about the answers to its ask, each
// thing to do once, with the hosts it is about. link is a request's page, or
// "" when the hub can't name it.
func nextAfterAsk(answers []egressAskAnswer, link func(request string) string) string {
	var steps, requests, allowed, tooMany, takenBack []string
	var rejected []egressAskAnswer
	pending := map[string][]string{}
	own := map[string]bool{} // the requests this call made or changed
	for _, answer := range answers {
		switch answer.Outcome {
		case store.EgressAskCreated, store.EgressAskKept, store.EgressAskJoined:
			if !slices.Contains(requests, answer.Request) {
				requests = append(requests, answer.Request)
			}
			pending[answer.Request] = append(pending[answer.Request], answer.Host)
			own[answer.Request] = own[answer.Request] || answer.Outcome != store.EgressAskJoined
		case store.EgressAskTakenBack:
			takenBack = append(takenBack, answer.Host)
		case egressAskAllowed:
			allowed = append(allowed, answer.Host)
		case store.EgressAskRejectedBefore:
			rejected = append(rejected, answer)
		case store.EgressAskTooManyPending:
			tooMany = append(tooMany, answer.Host)
		}
	}

	send := "Tell your owner so with send_message"
	for _, request := range requests {
		where := "in the control room under Settings → Egress"
		if page := link(request); page != "" {
			where = "at " + page
			send = "Send your owner each link here with send_message"
		}
		decides := "An admin decides " + where + " on " + strings.Join(pending[request], ", ") + "."
		if !own[request] {
			decides = "You or a teammate already asked for what follows, and it is still waiting. " + decides
		}
		steps = append(steps, decides)
	}
	if len(requests) > 0 {
		steps = append(steps, send+", naming the hosts and why you need them. Each stays closed until it is allowed: "+
			"carry on with what doesn't need it. You are woken with the decision, so don't ask again.")
	}
	if len(takenBack) > 0 {
		steps = append(steps, "You no longer ask for "+strings.Join(takenBack, ", ")+". A host a teammate asks for in the same request "+
			"stays in it for them. If you told your owner of the request, tell them what changed.")
	}
	if len(allowed) > 0 {
		steps = append(steps, "Your allowlist already holds "+strings.Join(allowed, ", ")+". Try again: a host just added takes a few "+
			"seconds. If it still fails, the cause is not the allowlist, or you are using another port.")
	}
	for _, answer := range rejected {
		said := "An admin rejected " + answer.Host + " for you"
		if answer.Note != "" {
			said += fmt.Sprintf(", with the note %q", answer.Note)
		}
		steps = append(steps, said+". Don't ask for it again: do without it, or tell your owner if you can't.")
	}
	if len(tooMany) > 0 {
		steps = append(steps, fmt.Sprintf("Not asked for: %s, and nothing changed. You would be waiting on more than %d requests, the most a loop may have. "+
			"Ask again once one of them is decided.", strings.Join(tooMany, ", "), store.MaxPendingEgressRequests))
	}
	if len(steps) == 0 {
		return "Nothing changed: nothing you asked for in this request still waits. What you asked for there is already decided."
	}
	return strings.Join(steps, " ")
}
