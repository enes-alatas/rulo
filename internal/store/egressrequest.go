package store

import (
	"context"
	"slices"
)

// The states a host of an egress request goes through. A pending one is
// allowed, rejected or withdrawn; a rejected one can be reopened or allowed
// later. A request is pending while any host of it is, then rejected if one
// is, then allowed if one is.
const (
	EgressRequestPending   = "pending"
	EgressRequestAllowed   = "allowed"
	EgressRequestRejected  = "rejected"
	EgressRequestWithdrawn = "withdrawn"
)

// Whose list an allowed request put its host on.
const (
	EgressForTeam = "team"
	EgressForHub  = "hub"
)

// What a loop's ask came to.
const (
	EgressAskCreated        = "created"
	EgressAskJoined         = "joined"
	EgressAskRejectedBefore = "rejected_before"
	EgressAskTooManyPending = "too_many_pending"
	// EgressAskKept and EgressAskTakenBack are a change's alone: a host the
	// loop asked for in the request before and still does, or no longer does.
	EgressAskKept      = "kept"
	EgressAskTakenBack = "taken_back"
)

// MaxPendingEgressRequests is how many requests one loop may have pending.
const MaxPendingEgressRequests = 5

// MaxEgressRequestHosts is how many hosts one ask may name, and how many a
// change may leave waiting in a request.
const MaxEgressRequestHosts = 10

// EgressRequest is the hosts a docker loop asked to reach past the egress
// wall in one ask, which an admin decides together (ADR-0028).
type EgressRequest struct {
	ID string
	// Team is the asking loops' team, "" for loops in none.
	Team      string
	State     string
	CreatedAt int64
	// Version counts the changes to what the request asks for, from 1.
	Version int
	Hosts   []EgressRequestHost
}

// EgressRequestHost is one host of a request. A host can be decided ahead
// of the others, as when an admin puts it on a list by hand.
type EgressRequestHost struct {
	// Host is the entry as a list would store it, "host" or "host:port".
	Host  string
	State string
	// DecidedAt is when the host left pending, 0 before; DecidedBy is who
	// did it, "" for one that was withdrawn.
	DecidedAt int64
	DecidedBy string
	// AllowedFor is EgressForTeam or EgressForHub once allowed.
	AllowedFor string
	// Note is what the admin who rejected it wrote for the loops.
	Note string
	// Loops is who asks for the host: the loop that made the request, and
	// teammates that asked for the same host since.
	Loops []EgressRequestLoop
}

// Asked reports whether a loop still asks for the host.
func (host EgressRequestHost) Asked() bool {
	return slices.ContainsFunc(host.Loops, func(asking EgressRequestLoop) bool { return asking.WithdrawnAt == 0 })
}

// AskedBy reports whether the loop has a part in the request: it still asks
// for a host of it, or it took back the whole of it.
func (request *EgressRequest) AskedBy(loopID string) bool {
	return slices.ContainsFunc(request.Hosts, func(host EgressRequestHost) bool {
		return slices.ContainsFunc(host.Loops, func(asking EgressRequestLoop) bool {
			return asking.LoopID == loopID && (asking.WithdrawnAt == 0 || request.State == EgressRequestWithdrawn)
		})
	})
}

// ToDecide is the hosts a decision on the request is about: those in the
// request's own state that a loop still asks for.
func (request *EgressRequest) ToDecide() []EgressHostRef {
	var refs []EgressHostRef
	for _, host := range request.Hosts {
		if host.State == request.State && host.Asked() {
			refs = append(refs, EgressHostRef{RequestID: request.ID, Host: host.Host})
		}
	}
	return refs
}

// EgressHostRef names one host of one request.
type EgressHostRef struct{ RequestID, Host string }

// EgressRequestLoop is one loop asking for one host of a request.
type EgressRequestLoop struct {
	LoopID string
	// Name is what the loop is called now, or was when it asked once it is
	// gone.
	Name   string
	Reason string
	// AskedAt, WithdrawnAt and ToldAt are Unix milliseconds. WithdrawnAt is
	// when the loop left the team or the hub, or took the whole request
	// back, ToldAt when it was last told the outcome; both are 0 until then.
	AskedAt     int64
	WithdrawnAt int64
	ToldAt      int64
}

// EgressOutcome is what came of one loop's ask, which it has not been told.
type EgressOutcome struct {
	RequestID string
	Host      string
	// State is allowed or rejected, or withdrawn for a loop that left the
	// request, whatever became of it since.
	State string
	// By is who decided, "" for a withdrawal.
	By   string
	Note string
	// At is when it was decided or withdrawn.
	At int64
}

// EgressAsk is one loop asking for hosts, with one reason for them all.
type EgressAsk struct {
	LoopID string
	Hosts  []EgressAskHost
	Reason string
	At     int64
}

// EgressAskHost is one host of an ask.
type EgressAskHost struct {
	Host string
	// Overlapping is every entry that would open a port Host would, Host
	// among them: a rejection of any of them answers the ask.
	Overlapping []string
}

// EgressAskOutcome is what the ask for one host came to.
type EgressAskOutcome struct {
	Host    string
	Outcome string
	// RequestID is the request the host is in, "" for
	// EgressAskTooManyPending.
	RequestID string
	// Note is what the admin wrote, for EgressAskRejectedBefore.
	Note string
}

// EgressDecision is an admin's decision on a request.
type EgressDecision struct {
	By string
	At int64
	// For is whose list an allow puts the host on.
	For string
	// Covered is the pending hosts of other requests that the allow answers
	// too, which are closed as allowed with it.
	Covered []EgressHostRef
	// Hosts is the request's own hosts Covered was worked out from. An allow
	// with Covered that is about others by now is ErrEgressRequestChanged,
	// or it would close asks for a host it put on no list.
	Hosts []EgressHostRef
	// Note is a reject's word to the loops, "" for none.
	Note string
	// Version is the request's as the admin read it. 0, for one who can't
	// say, decides only a request of one host that has never changed.
	Version int
}

// EgressRequestStore holds what loops ask to reach past the egress wall.
type EgressRequestStore interface {
	// Ask records the loop's ask in one write and says what it came to for
	// each host, in order. A host its team has pending is joined there, its
	// own ask included, for EgressAskJoined; the others make one request,
	// for EgressAskCreated. EgressAskRejectedBefore leaves out a host the
	// loop was rejected for a port of. With too many requests pending,
	// nothing is stored, and every other host is EgressAskTooManyPending.
	// ErrNotFound for a loop the hub doesn't have.
	Ask(ctx context.Context, ask EgressAsk) ([]EgressAskOutcome, error)
	// Change makes ask what its loop asks for in the pending request id, in
	// one write, and says what came of each host: those of the ask in order,
	// as Ask does or EgressAskKept, then each EgressAskTakenBack. A host
	// taken back stays for a teammate that asks for it, and otherwise leaves
	// the request, which is withdrawn when that leaves it none. A change
	// that alters the request gives it a new version. With too many requests
	// pending, nothing is stored, as for Ask. It returns ErrNotFound for a
	// loop with no part in the request or of another team by now,
	// ErrEgressRequestDecided once it is not pending, ErrEgressRequestNotMaker
	// for a new host from a loop that only joined it, and
	// ErrEgressRequestFull when too many would wait in it.
	Change(ctx context.Context, id string, ask EgressAsk) ([]EgressAskOutcome, error)
	// Get returns one request, or ErrNotFound.
	Get(ctx context.Context, id string) (*EgressRequest, error)
	// List returns the requests in state, or every one for "", newest first.
	List(ctx context.Context, state string) ([]*EgressRequest, error)
	// Allow puts the hosts of a pending or rejected request on the list
	// decision names and marks them allowed, in one write. It returns
	// ErrEgressRequestDecided for a request already allowed or withdrawn,
	// ErrEgressRequestChanged when it isn't as the admin read it,
	// ErrEgressRequestNoLoop when no loop asks any more, and
	// ErrEgressRequestNoTeam for the team's list when there is no team.
	Allow(ctx context.Context, id string, decision EgressDecision) error
	// Reject marks a pending request's hosts rejected, with the decision's
	// note, or returns ErrEgressRequestDecided or ErrEgressRequestChanged.
	Reject(ctx context.Context, id string, decision EgressDecision) error
	// Reopen makes a rejected request's hosts pending again. It returns
	// ErrEgressRequestDecided for a request in another state,
	// ErrEgressRequestNoLoop when no loop asks any more, and ErrDuplicate
	// when the team has one of the hosts pending in another request.
	Reopen(ctx context.Context, id string) error
	// Cover marks the pending hosts among refs allowed, for a host an admin
	// put on a list by hand.
	Cover(ctx context.Context, refs []EgressHostRef, decision EgressDecision) error
	// Untold returns what came of the loop's asks that it has not been told,
	// oldest first.
	Untold(ctx context.Context, loopID string) ([]EgressOutcome, error)
	// MarkTold records that the loop was told of outcomes. One that has
	// changed since Untold returned it stays untold.
	MarkTold(ctx context.Context, loopID string, outcomes []EgressOutcome, at int64) error
	// Sources names the request each host on a list came from: the hub's
	// for "", or the team's.
	Sources(ctx context.Context, team string) (map[string]string, error)
	// Unlist forgets where hosts taken off a list came from.
	Unlist(ctx context.Context, team string, hosts []string) error
}

// Why an egress request can't be decided, or changed, as asked.
const (
	ErrEgressRequestDecided  = sentinelError("store: egress request already decided")
	ErrEgressRequestChanged  = sentinelError("store: egress request is not as it was read")
	ErrEgressRequestNoLoop   = sentinelError("store: no loop asks for these hosts any more")
	ErrEgressRequestNoTeam   = sentinelError("store: egress request has no team")
	ErrEgressRequestNotMaker = sentinelError("store: another loop made this egress request")
	ErrEgressRequestFull     = sentinelError("store: egress request would hold too many hosts")
)
