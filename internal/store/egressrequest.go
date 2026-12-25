package store

import "context"

// The states an egress request goes through. A pending one is allowed,
// rejected or withdrawn; a rejected one can be reopened or allowed later.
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
)

// MaxPendingEgressRequests is how many requests one loop may have pending.
const MaxPendingEgressRequests = 5

// EgressRequest is a host docker loops asked to reach past the egress wall,
// and what an admin decided (ADR-0028).
type EgressRequest struct {
	ID string
	// Host is the entry as a list would store it, "host" or "host:port".
	Host string
	// Team is the asking loops' team, "" for loops in none.
	Team      string
	State     string
	CreatedAt int64
	// DecidedAt is when the request left pending, 0 before; DecidedBy is
	// who did it, "" for one that was withdrawn.
	DecidedAt int64
	DecidedBy string
	// AllowedFor is EgressForTeam or EgressForHub once allowed.
	AllowedFor string
	// Note is what the admin who rejected it wrote for the loops.
	Note  string
	Loops []EgressRequestLoop
}

// EgressRequestLoop is one loop's part in a request.
type EgressRequestLoop struct {
	LoopID string
	// Name is what the loop is called now, or was when it asked once it is
	// gone.
	Name   string
	Reason string
	// AskedAt, WithdrawnAt and ToldAt are Unix milliseconds. WithdrawnAt is
	// when the loop left the team or the hub, ToldAt when it was last told
	// the outcome; both are 0 until then.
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

// EgressAsk is one loop asking for a host.
type EgressAsk struct {
	LoopID string
	Host   string
	// Overlapping is every entry that would open a port Host would, Host
	// among them: a rejection of any of them answers the ask.
	Overlapping []string
	Reason      string
	At          int64
}

// EgressDecision is an admin's decision on a request.
type EgressDecision struct {
	By string
	At int64
	// For is whose list an allow puts the host on.
	For string
	// Covered is the other pending requests the allow answers too, which
	// are closed as allowed with it.
	Covered []string
	// Note is a reject's word to the loops, "" for none.
	Note string
}

// EgressRequestStore holds what loops ask to reach past the egress wall.
type EgressRequestStore interface {
	// Ask records the loop's ask and says what it came to: EgressAskCreated,
	// or EgressAskJoined when its team has that host pending, its own ask
	// included. EgressAskRejectedBefore, with the loop's rejected request for
	// a port this host would open, and
	// EgressAskTooManyPending, with none, store nothing. ErrNotFound for a
	// loop the hub doesn't have.
	Ask(ctx context.Context, ask EgressAsk) (outcome string, request *EgressRequest, err error)
	// Get returns one request, or ErrNotFound.
	Get(ctx context.Context, id string) (*EgressRequest, error)
	// List returns the requests in state, or every one for "", newest first.
	List(ctx context.Context, state string) ([]*EgressRequest, error)
	// Allow puts a pending or rejected request's host on the list decision
	// names and marks it allowed, in one write. It returns
	// ErrEgressRequestDecided for one already allowed or withdrawn,
	// ErrEgressRequestNoLoop when no loop asks any more, and
	// ErrEgressRequestNoTeam for the team's list when there is no team.
	Allow(ctx context.Context, id string, decision EgressDecision) error
	// Reject marks a pending request rejected, with the decision's note, or
	// returns ErrEgressRequestDecided.
	Reject(ctx context.Context, id string, decision EgressDecision) error
	// Reopen makes a rejected request pending again. It returns
	// ErrEgressRequestDecided for one in another state,
	// ErrEgressRequestNoLoop when no loop asks any more, and ErrDuplicate
	// when the team has that host pending in another request.
	Reopen(ctx context.Context, id string) error
	// Cover marks the pending requests among ids allowed, for a host an
	// admin put on a list by hand.
	Cover(ctx context.Context, ids []string, decision EgressDecision) error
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

// Why an egress request can't be decided as asked.
const (
	ErrEgressRequestDecided = sentinelError("store: egress request already decided")
	ErrEgressRequestNoLoop  = sentinelError("store: no loop asks for this host any more")
	ErrEgressRequestNoTeam  = sentinelError("store: egress request has no team")
)
