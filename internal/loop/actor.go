package loop

import (
	"context"
	crand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/enes-alatas/rulo/internal/bus"
	"github.com/enes-alatas/rulo/internal/claude"
	"github.com/enes-alatas/rulo/internal/runtime"
	"github.com/enes-alatas/rulo/internal/store"
	"github.com/enes-alatas/rulo/internal/surface"
)

// Loop states (exposed to the UI via loop_status bus items).
const (
	StateAsleep   = "asleep"
	StateWaking   = "waking"
	StateBusy     = "busy"
	StateIdle     = "idle"
	StateDraining = "draining"
	StatePaused   = "paused"
	// StateWorkstationDown overlays every other state — pause included —
	// while the loop's workstation is unreachable for a reason nobody chose
	// (ADR-0017): it is the alert the operator must act on. Ensure
	// self-heals it at next wake.
	StateWorkstationDown = "workstation_down"
	// StateWorkstationOff is the calm counterpart: the workstation is down
	// because the operator switched it off (ADR-0021). It is equally
	// not-running, so the fleet says so, but it is expected rather than
	// wrong — and it yields to pause, which is a statement about the loop
	// rather than its machine.
	StateWorkstationOff = "workstation_off"
	// StateModelUnrecognized: the API does not know the loop's model, so
	// every turn would fail the same way (#289). The loop takes none until
	// the operator edits the model; the refusal's sentence is on the loop
	// as model_refusal. It outranks pause, because pause will not fix it,
	// and yields to a dead workstation, which must be fixed first.
	StateModelUnrecognized = "model_unrecognized"
	// StateCapped: the loop's Claude login is over its plan cap, or it is at
	// its own daily cap, so it sleeps until the windows over it reset or the
	// hub's local day turns (ADR-0047). A loop in its turn stays
	// busy until the turn ends. Every other hold outranks it, since each is
	// something the operator must undo for this loop in particular.
	StateCapped = "capped"
)

// Why a workstation is down, for the control room: nothing when it is up,
// and otherwise which of these it is, since each asks something different
// of the operator (ADR-0021, #55).
const (
	// DownReasonPoweredOff: the operator switched it off. Calm.
	DownReasonPoweredOff = "powered_off"
	// DownReasonNotProvisioned: there is no workstation, and none has ever
	// been seen up, so none was built. Calm: the first wake builds it. A
	// workstation that goes missing after that is unreachable.
	DownReasonNotProvisioned = "not_provisioned"
	// DownReasonUnauthenticated: the machine may be fine, but there is no
	// usable Claude credential to run claude under: none is configured, or
	// the API refused the one in use (#405). The fix is on the Settings page
	// or in the host's login, not in the power controls.
	DownReasonUnauthenticated = "unauthenticated"
	// DownReasonUnreachable: it should be running and isn't. The alert.
	DownReasonUnreachable = "unreachable"
	// DownReasonHubUnreachable: claude runs, but its Rulo MCP server did
	// not connect, so the loop cannot send anything (#476). The workstation
	// cannot reach the hub's loop listener, or the hub refused its token.
	DownReasonHubUnreachable = "hub_unreachable"
	// DownReasonContainmentPending: the loop was moved to gVisor, and the
	// hub stopped the workstation it had in a plain container (ADR-0077).
	// Calm: the next wake makes the one under gVisor.
	DownReasonContainmentPending = "containment_pending"
)

// The operator's power controls, as passed to Power.
const (
	PowerRestart  = "restart"
	PowerOff      = "poweroff"
	PowerOn       = "poweron"
	PowerRecreate = "recreate"
)

const (
	maxInbox        = 100
	backoffStart    = 10 * time.Second
	backoffCap      = 5 * time.Minute
	recentTurnCount = 5
	// deadResumeLimit is how many resumes may die before the CLI announces
	// itself before the session is written off as unusable. Two, so a single
	// transient failure still gets its ordinary retry.
	deadResumeLimit = 2
	// crashAttemptLimit is how many claude processes may die running an
	// envelope before it is dropped (ADR-0026). Three, so a kill from outside
	// costs a message nothing, and one that kills every process still lets
	// the queue move.
	crashAttemptLimit = 3
	// drainGrace bounds a stdin-close drain; a process that ignores EOF is
	// killed rather than left parking the loop (and any queued work) forever.
	drainGrace = 30 * time.Second
	// backgroundHold is how long a loop's process is held open past the
	// end of its last turn while background commands it started run: a
	// command's exit wakes the loop only while the process lives (#1709).
	// Four hours, the longest next-wake a loop may ask for.
	backgroundHold = 4 * time.Hour
	// egressDecidedWait is how long after an admin decides on a loop's
	// egress request the loop is woken, so that the next decisions of the
	// same sitting ride with it (#2046).
	egressDecidedWait = 10 * time.Second

	defaultHealthInterval = 45 * time.Second
	healthCheckTimeout    = 10 * time.Second
	// powerTimeout bounds one power control. Generous because recreate on a
	// cold image pulls and builds before it can answer.
	powerTimeout = 10 * time.Minute
	// procStopGrace is how long a power control waits for the claude process
	// it killed to close its stdout before carrying on regardless.
	procStopGrace = 10 * time.Second
)

// poweredOffDetail is what the control room shows for a workstation the
// operator switched off; down_reason carries the machine-readable half.
const poweredOffDetail = "powered off by the operator"

// Deps wires an actor to the rest of the system without import cycles.
type Deps struct {
	Store store.Store
	Bus   *bus.Bus
	// Runtimes holds the available SandboxRuntime implementations by kind;
	// each loop runs on the one its runtime field names (ADR-0018).
	Runtimes        map[string]runtime.Runtime
	PartialMessages bool
	Logger          *slog.Logger

	// WorkstationHealthInterval paces each loop's liveness poll; 0 means
	// the default. The docker runtime answers from one batched sweep behind
	// a short TTL, so the interval is about UI freshness, not cost.
	WorkstationHealthInterval time.Duration
	// ProblemDownGrace is how long a workstation stays down before the
	// health check opens a problem for it (ADR-0053); 0 means the default.
	ProblemDownGrace time.Duration
	// ExitGrace is how long a claude that has closed its output is given to
	// exit before the hub ends it (#1247); 0 means the drain's grace.
	ExitGrace time.Duration
	// BackgroundHold is how long an idle process is held open while
	// background commands it started run (#1709); 0 means backgroundHold.
	BackgroundHold time.Duration
	// SendOutage reports whether the surface the loop's latest send failed
	// on looks down, which holds its send_failed wake and notice (#1144).
	// NewManager sets it; nil holds nothing.
	SendOutage func(loopID string) bool

	// RenderPrompt builds a loop's prompt text for one wake (peers and rules
	// are resolved at call time so every wake sees the current fleet).
	RenderPrompt func(loopRecord *store.Loop) Prompt
	// MCPEndpoint returns the hub MCP URL reachable from this loop's
	// runtime ("" = don't connect the tool). Wired in cmd, which knows the
	// listen address and each runtime's network path to it (ADR-0026).
	MCPEndpoint func(loopRecord *store.Loop) string
	// OnTurnStart opens the loop's per-turn send budget (ADR-0026), and
	// says whether the turn answers another loop: a message from one woke
	// it, which the storm guard counts what it sends by (ADR-0025, #1971).
	OnTurnStart func(loopRecord *store.Loop, answering bool)
	// SendsThisTurn summarizes the messages the loop has sent since its
	// budget last opened — what a redelivered batch's fresh session is told,
	// so it can identify the lost turn's sends and not repeat them
	// (ADR-0026).
	SendsThisTurn func(loopID string) []string
	// OnTurnDone reschedules the loop's next tick after any completed turn,
	// from what its next-wake trailer asked for.
	OnTurnDone func(loopRecord *store.Loop, wake NextWake)
	// ClaudeToken returns the token of the Claude login called login, ""
	// for the default: the default's access token, else the stored
	// setup-token, and another login's access token; "" while it has none
	// (ADR-0058, ADR-0060). A contained loop wakes only while its login has
	// one, and never holds it: the Claude proxy adds it to the loop's model
	// requests. Bare loops use the host login and never call it.
	ClaudeToken func(ctx context.Context, login string) (string, error)
	// ObserveModel is told, at each init, what the loop's process reported
	// for the model it was spawned on: the model list keeps what the
	// default runtime's aliases run as (ADR-0033). Nil in tests that do not
	// care.
	ObserveModel func(loopRecord *store.Loop, spawned, resolved string)
	// PlanUsage keeps the plan usage a loop's process reports, the newest
	// for the Claude login the loop runs on (ADR-0060). Nil in tests that
	// do not care.
	PlanUsage *PlanUsage
	// PlanCap judges each Claude login's plan cap: while the loop's holds,
	// the loop takes no turns (ADR-0047, ADR-0060). Nil in tests that do
	// not care, which never cap.
	PlanCap *PlanCap
	// Release spaces out the first turns of the loops a lift lets go
	// (ADR-0047, #1982). Nil in tests that do not care, which let every
	// loop go at once.
	Release *Release
	// CloudUsage reads the plan usage of a cloud loop's login when the
	// loop ends a turn, which reports none itself (#1285). Nil in tests
	// that do not care, which never read it.
	CloudUsage *CloudUsage
	// CloudGate is what the checks of the public address say about waking
	// a cloud loop: while it holds, a cloud loop takes no turns (ADR-0056).
	// Nil in tests that do not care, which never hold one.
	CloudGate *CloudGate
	// SecretsChanged is called after the actor replaces a secret, a cloud
	// loop's hub token, so the redactor learns it. Nil in tests that do not
	// care.
	SecretsChanged func(ctx context.Context)
	// EgressReach says whether the egress wall lets a loop through to a host
	// an admin allowed it. Nil in tests that do not care, where every
	// allowed host is open.
	EgressReach func(ctx context.Context, loopRecord *store.Loop, host string) EgressReach
	// DataDir is the hub's data directory, where a rehomed loop's
	// auto-memory waits for its workstation (#624). "" carries none.
	DataDir string
	// GitHubHelpers is spool-github by runtime kind, as each runtime's
	// workstation runs it (#1054). A loop holding a github-app on a runtime
	// listed is handed it; on any other, its git and gh get no token.
	GitHubHelpers map[string]GitHubHelper
}

func (deps *Deps) log() *slog.Logger {
	if deps.Logger == nil {
		return slog.Default()
	}
	return deps.Logger
}

// runtimeFor picks the runtime a loop runs on. Unknown kinds return nil —
// callers surface that as a workstation problem rather than crashing the
// server (a DB written by a newer Rulo could name a kind this build lacks).
func (deps *Deps) runtimeFor(kind string) runtime.Runtime {
	if kind == "" {
		kind = store.RuntimeBare
	}
	return deps.Runtimes[kind]
}

type cmd struct {
	kind     string // deliver|tick|pause|resume|kill|update|power|rotate|rehome|acknowledge|cap|cloud|handoff|shutdown
	env      Envelope
	fixed    bool // for tick: at a time the operator set, so a turn it falls in doesn't drop it
	loop     *store.Loop
	verb     string     // for power
	reason   string     // for rotate: a store.RotationReason* value
	reply    chan error // for a command its caller waits on (ask)
	symptom  string     // for acknowledge
	cleared  chan bool  // for acknowledge: whether a problem was open
	answered bool       // for handoff: whether the session was handed its connections
}

// Actor owns one loop: a single goroutine serializing every command,
// event and timer for that loop, and the claude process it drives.
type Actor struct {
	deps          Deps
	cmds          chan cmd
	stopped       chan struct{} // closed when the actor's loop returns, so no caller waits on it
	id            string        // the loop's id, fixed for the actor's life, so safe from any goroutine
	stateSnap     atomic.Value  // string; last published state, for REST reads
	healthSnap    atomic.Value  // workstationSnap; last workstation poll, for REST reads
	offSnap       atomic.Bool   // the operator's power-off intent, for REST reads
	mcpSnap       atomic.Value  // MCPReach; the latest init's, for REST reads
	rehomeSnap    atomic.Bool   // a rehome is asked for and not yet landed, for REST reads
	ensureSnap    atomic.Bool   // a wake is ensuring the workstation, for REST reads
	problemsSnap  atomic.Value  // []store.Problem; the open problems, for REST reads
	dailyCapSnap  atomic.Int64  // when the loop's daily cap lets it go, 0 when it doesn't hold, for REST reads
	limitSnap     atomic.Int64  // when the usage limit holding the loop resets, 0 when none does, for REST reads
	limitedSnap   atomic.Bool   // a usage limit that refused a turn holds the loop, for REST reads
	releaseSnap   atomic.Int64  // the slot a lifted loop waits for, 0 when none, for REST reads
	failSnap      atomic.Value  // string; how the loop's last try to run failed, "" for none, for REST reads
	owedSnap      atomic.Int64  // since when queued work has waited for a turn, 0 for none, for the wake check
	turnStartedAt atomic.Int64  // when the latest turn started, which answers every wake owed before it
	wakeMu        sync.Mutex    // orders opening, acknowledging and clearing wake_missed, which run on three goroutines
	problemsMu    sync.Mutex    // one read of the open problems at a time, so the last one stored is the newest

	// containmentSnap is what the loop's workstation runs under as last
	// seen, a string, for REST reads: "" while the hub knows of none.
	containmentSnap atomic.Value

	// The turn clock (#1260), read by the turn check outside the actor, so
	// an actor that stopped answering mid-turn is caught as well as a slow
	// turn. Under stuckMu, which also orders opening, acknowledging and
	// clearing turn_stuck: since when the running turn has run, 0 for none
	// or with the limit off; the limit it took as it started; and the start
	// of the turn whose problem the operator acknowledged, which is not
	// opened again.
	stuckMu      sync.Mutex
	runningSince int64
	runningLimit time.Duration
	stuckAcked   int64

	// The wakes asked of the loop from outside it, a tick or a delivery,
	// that it has not finished handling, and since when: what an actor that
	// has stopped reading its commands still owes (#1143).
	wakesMu      sync.Mutex
	wakesAsked   int
	wakesAskedAt int64

	// The commands sent while cmds was full, oldest first, which one
	// goroutine feeds into it as it drains: a sender never waits on an
	// actor that has stopped reading (#1259).
	overflowMu sync.Mutex
	overflow   []cmd
	feeding    bool // a feedOverflow is running; it alone writes the overflow into cmds

	// goroutine-owned state below
	loop         store.Loop
	state        string
	paused       bool
	wsDown       bool   // workstation down and the operator must act; overlays the state
	wsReason     string // the down_reason, when the workstation is not up
	wsDetail     string // why, when the workstation is not up
	wsEverUp     bool   // seen up once, so built: missing after that is lost, not unbuilt
	proc         runtime.Proc
	procEvents   <-chan claude.Event
	envStale     bool // an env-var changed under the live process, which closes at the next quiet boundary (#640)
	inbox        []Envelope
	currentBatch []Envelope // in-flight batch, kept for redelivery on session loss
	turn         *store.Turn
	redelivered  bool         // next batch repeats a turn whose session was lost mid-flight
	lostSends    []string     // sends made by every lost attempt of the turn being redelivered
	freshSpawn   bool         // current process was started with --session-id (not resume)
	sawInit      bool         // current process got as far as announcing itself
	deadResumes  int          // consecutive resumes that died before announcing
	activeModel  string       // model the CLI reported at init, for the turn record
	spawnModel   string       // model the running process was started on, which an edit does not change
	lastCall     claude.Usage // usage of the in-flight turn's latest API call (assistant event)
	killedFor    string       // why the hub killed the current process, for the turn it ends
	// The live process's background commands (#1709): how many it last
	// reported running, why the hub is ending them when it is, and when
	// the last turn the hub started ended, which the hold is counted from:
	// a turn of the CLI's own does not move it, so a chain of commands
	// started from background turns ends with the hold too.
	background int
	endingBy   string
	holdFrom   time.Time
	notified   bool // the CLI said a command exited, and no turn of its own has taken it yet
	turnTaken  bool // the CLI replayed the hub's message for the turn in flight
	replays    bool // the live process replays the hub's messages, so turnTaken can be read
	endedTold  int  // ended background commands the turn in flight was told of
	backoff    time.Duration

	// turnAnswering is whether the turn in flight answers a loop, which
	// the storm guard counts what it sends by (ADR-0025, #1971).
	// answeringCommands is how many of the background commands a turn
	// answering a loop started, and answeredExit that one may have exited
	// since a turn of the CLI's own last opened: a command's exit wakes a
	// turn that answers as the one that started it did. The CLI reports a
	// count, not which command exited, so a doubt counts as answering.
	turnAnswering     bool
	answeringCommands int
	answeredExit      bool
	// unwritten is the session id mintSession chose, while nothing says the
	// CLI has written it: a process killed at its init leaves no session
	// (FIDELITY.md). So a wake whose spawn failed, or whose process died
	// before the API answered it once, leaves an id with nothing behind it,
	// and the next wake ends it and begins another instead of resuming what
	// the CLI never wrote (#1532). A new id can't be in use, so this rests on
	// nothing the CLI does with an id it has seen. Once a turn has an answer
	// the session may be on disk, and it is resumed as any other is. A cloud
	// session is the cloud runtime's to carry on, so a cloud loop never has
	// one.
	unwritten string
	// rotated says the next fresh session succeeds one rotated by choice,
	// which a cloud loop carries on in its cloud session (#1278). The spawn
	// it reaches spends it, and so does any other retirement.
	rotated bool
	// hubServer is the name the hub's own MCP server has in the session
	// hubServerOf, the one that session was born with (ADR-0074); see
	// hubMCPServer.
	hubServer, hubServerOf string

	// The health check's watch (ADR-0053): errored turns in a row and when
	// the first of them ended, and since when the workstation has been down
	// for a reason that becomes a problem once downTimer fires.
	errorTurns   int
	firstErrorAt int64
	downSince    int64
	// The send_failed watch (#1144): sendWoken is whether the open problem
	// has had its one wake, and sendHeld whether an outage holds its wake
	// and notice. An acknowledgement's silence is on the failures' rows
	// (#1588), so a restart keeps it.
	sendWoken bool
	sendHeld  bool

	// loginRejected holds the unauthenticated alert through the spawns and
	// health polls that would otherwise clear it: the machine is up, the
	// login is not, and only a turn that authenticates says it is back.
	loginRejected bool
	// hubUnreachable holds the hub_unreachable alert the same way: the
	// machine is up, its claude cannot reach the hub, and only a spawn whose
	// Rulo MCP server connects says it can again.
	hubUnreachable bool
	// turnRefusal is the CLI's sentence when the API refused the running
	// turn's login, empty otherwise.
	turnRefusal string
	// turnLimited reports that the API refused the running turn on the
	// plan's usage limit, and turnLimitResets when that limit resets, 0
	// when the stream didn't say (#1649).
	turnLimited     bool
	turnLimitResets int64
	// usageLimitUntil is when a usage limit that refused a turn resets: the
	// loop is held, as a capped loop is, until then; usageLimitOpen holds it
	// so until the operator continues it, when the refusal named no reset
	// (usagelimit.go).
	usageLimitUntil int64
	usageLimitOpen  bool

	// Context rotation (ADR-0022): the loop sheds its context proactively,
	// before the window's degradation zone, by writing a handoff note as its
	// session's last turn and starting fresh from it.
	fillPct int // context fill of the last measured turn, percent of the model's window (0 = unknown)
	// armPct/forcePct are the rotation thresholds this wake runs on. Read
	// once at the start of each wake rather than on every measurement: they
	// are operator settings that change between wakes, not within one, and
	// the actor goroutine was querying the store up to four times a turn
	// for an answer that could not have moved.
	armPct       int
	forcePct     int
	armed        bool   // fill crossed the arm threshold; rotate at the next quiet boundary
	rotateAsked  string // why a rotation was asked for at the next quiet boundary ("" = not asked)
	handoffTurn  bool   // the in-flight turn is the rotation's handoff request
	rotateOnExit bool   // rotate to a fresh session once the draining process exits
	handoffNote  string // captured handoff reply, carried into the next fresh session's preamble
	// handoffReason is why the latest rotation was taken: what its handoff
	// turn was told, and what the fresh session after it is told.
	handoffReason string
	// The standing-instructions note this session is owed, and the hash it
	// will be worth once the note lands. Both are held until a turn carries
	// the note, so a spawn that dies first still owes it (#162).
	promptDelta string
	promptHash  string
	// The lost-send news this wake owes the loop, and the messages it
	// covers. Held until a turn carries it, so a spawn that dies first
	// still owes it; the store is the record, so a retired session simply
	// leaves it to be collected again (#154).
	sendFailure    *Envelope
	sendFailureIDs []int64
	// The reactions to the loop's messages that the next turn tells it of,
	// and their rows: collected before each turn, marked told when one
	// completes, as the lost-send news is (ADR-0040).
	reactionNote *Envelope
	reactionIDs  []int64
	// The votes in the loop's polls and the polls that closed, which the
	// next turn tells it of, and their rows: collected and marked as the
	// reactions are (ADR-0041).
	pollNote     *Envelope
	pollVoteIDs  []int64
	pollCloseIDs []int64
	// What came of the loop's egress asks, which the next turn tells it of:
	// collected and marked as the reactions are (ADR-0028).
	egressOutcomes []store.EgressOutcome
	// egressTimer runs from the first decision on the loop's egress asks to
	// the wake that tells it, egressWaking while it does.
	egressTimer  *time.Timer
	egressWaking bool
	// The news that the last turn's clock-time ask was not woken as
	// written, which the next turn tells the loop, and whether a turn has
	// carried it: spent when that turn completes (#1897). Held in memory
	// only, so a hub restart before the next wake loses it.
	wakeNote        *Envelope
	wakeNoteCarried bool

	powering bool // a power verb is running; nothing may spawn a process under it
	// wasCapped is whether a cap held when the actor last looked, so a "cap"
	// command or the daily cap's timer can tell a lift, which lets the
	// loop go, from a cap.
	wasCapped bool
	// The loop's spend today, as its daily cap last read it, and the day it
	// is for: read again when spendStale says a turn recorded a cost since.
	spendToday float64
	spendDay   int64
	spendStale bool
	// cloudTickDropped is whether the public address held a tick of the
	// cloud loop, so the check that lets it go wakes it with one.
	cloudTickDropped bool

	idleTimer   *time.Timer
	retryTimer  *time.Timer
	healthTimer *time.Timer
	downTimer   *time.Timer
	sendTimer   *time.Timer
	// dailyCapTimer fires when the day turns under a loop its daily cap holds.
	dailyCapTimer *time.Timer
	// usageLimitTimer fires when the usage limit holding the loop resets.
	usageLimitTimer *time.Timer
	// releaseAt is the slot a lift gave the loop to wait for before its
	// first turn, unix ms, and 0 when it waits for none; releaseTimer
	// fires at it (#1982).
	releaseAt    int64
	releaseTimer *time.Timer

	// ensureRefusal is why a loop under gVisor, one leaving it, or one whose
	// containment can't be read, last failed to get its workstation, ""
	// once it has it; haltedForMove is whether the hub stopped the one it
	// had in a plain container, until the next is up; moveTried is whether
	// a wake was tried since the containment last changed (ADR-0077).
	ensureRefusal string
	haltedForMove bool
	moveTried     bool
}

func NewActor(deps Deps, loopRecord *store.Loop) *Actor {
	actor := &Actor{
		deps:    deps,
		cmds:    make(chan cmd, 32),
		stopped: make(chan struct{}),
		id:      loopRecord.ID,
		loop:    *loopRecord,
		state:   StateAsleep,
		// the defaults hold until the first wake reads the operator's:
		// a zero force threshold would read as "every turn is over it"
		armPct:   DefaultContextArmPercent,
		forcePct: DefaultContextForcePercent,
	}
	actor.paused = loopRecord.Status == store.StatusPaused
	actor.wasCapped = actor.capped()
	// A rotation the previous process completed left its note in the store;
	// the successor session has not had its first turn yet, so this actor is
	// the one that owes it the preamble (#66).
	actor.handoffNote = loopRecord.HandoffNote
	actor.handoffReason = loopRecord.RotateReason
	actor.offSnap.Store(loopRecord.WorkstationOff)
	actor.healthSnap.Store(workstationSnap{Health: runtime.Health{Up: true}}) // optimistic until the first poll
	// a loop that has finished a turn had a workstation once, so one missing
	// after a restart was lost rather than never built, unless its turns
	// all ran on the host before a rehome (#639)
	if _, err := deps.Store.Turns().Latest(context.Background(), loopRecord.ID); err == nil && !rehomedNotRun(loopRecord) {
		actor.wsEverUp = true
	}
	if loopRecord.WorkstationOff {
		// switched off before the orchestrator restarted: it is still off,
		// and still calmly so
		actor.healthSnap.Store(workstationSnap{Health: runtime.Health{Up: false, Detail: poweredOffDetail}})
	}
	actor.idleTimer = time.NewTimer(time.Hour)
	actor.idleTimer.Stop()
	actor.retryTimer = time.NewTimer(time.Hour)
	actor.retryTimer.Stop()
	actor.healthTimer = time.NewTimer(actor.healthInterval())
	actor.downTimer = time.NewTimer(time.Hour)
	actor.downTimer.Stop()
	actor.sendTimer = time.NewTimer(time.Hour)
	actor.sendTimer.Stop()
	actor.dailyCapTimer = time.NewTimer(time.Hour)
	actor.dailyCapTimer.Stop()
	actor.usageLimitTimer = time.NewTimer(time.Hour)
	actor.usageLimitTimer.Stop()
	actor.releaseTimer = time.NewTimer(time.Hour)
	actor.releaseTimer.Stop()
	actor.egressTimer = time.NewTimer(time.Hour)
	actor.egressTimer.Stop()
	actor.armDailyCap()
	actor.loadProblems()
	// a hub stopped mid-turn left turn_stuck open: no turn runs yet, so
	// the turn it was about ended with the hub
	actor.clearProblem(store.SymptomTurnStuck, store.ClearedByRecovery)
	go actor.run()
	return actor
}

// --- public API (thread-safe; commands are serialized onto the actor) ---

// ErrStopped is the answer of an actor that has shut down, as its loop is
// deleted or the hub stops: nothing will handle the command (#1113).
var ErrStopped = errors.New("the loop has stopped")

// send hands command to the actor without waiting on it, and reports false
// once it has stopped: a stopped actor reads nothing. A command that finds
// cmds full joins the overflow, behind any already there so the actor reads
// them in the order sent. Waiting instead held the sender, and the
// scheduler's tick pass is one sender for every loop: one actor that
// stopped reading its commands stopped every loop's ticks once its buffer
// filled (#1259). The wake check sees that actor's unread wakes, so it is
// the one that shows a problem.
func (actor *Actor) send(command cmd) bool {
	actor.overflowMu.Lock()
	defer actor.overflowMu.Unlock()
	select {
	case <-actor.stopped:
		return false
	default:
	}
	if len(actor.overflow) == 0 {
		select {
		case actor.cmds <- command:
			return true
		default:
		}
	}
	if !actor.feeding {
		actor.feeding = true
		actor.senderLog().Warn("the loop is not reading its commands; queueing them until it does", "kind", command.kind)
		go actor.feedOverflow()
	}
	actor.overflow = append(actor.overflow, command)
	return true
}

// feedOverflow moves the overflow into cmds as the actor reads it, oldest
// first, until it is empty. Should the actor stop first, what is left is
// dropped as a stopped actor's cmds are, and the wakes in it are settled.
func (actor *Actor) feedOverflow() {
	for {
		actor.overflowMu.Lock()
		if len(actor.overflow) == 0 {
			actor.feeding = false
			actor.overflowMu.Unlock()
			actor.senderLog().Info("the loop has read the commands queued for it")
			return
		}
		command := actor.overflow[0]
		actor.overflowMu.Unlock()
		select {
		case actor.cmds <- command:
		case <-actor.stopped:
			actor.overflowMu.Lock()
			dropped := actor.overflow
			actor.overflow, actor.feeding = nil, false
			actor.overflowMu.Unlock()
			for _, command := range dropped {
				if command.kind == "deliver" || command.kind == "tick" {
					actor.wakeHandled()
				}
			}
			return
		}
		actor.overflowMu.Lock()
		actor.overflow = actor.overflow[1:]
		actor.overflowMu.Unlock()
	}
}

// senderLog is the actor's logger for its senders' goroutines. Not
// actor.log(): the loop record that names is the actor goroutine's own.
func (actor *Actor) senderLog() *slog.Logger {
	logger := actor.deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return logger.With("loop_id", actor.id)
}

// ask sends command and waits for its reply, or ErrStopped should the
// actor stop first.
func (actor *Actor) ask(command cmd) error {
	command.reply = make(chan error, 1)
	if !actor.send(command) {
		return ErrStopped
	}
	select {
	case err := <-command.reply:
		return err
	case <-actor.stopped:
		// the command may have been answered just before the stop
		select {
		case err := <-command.reply:
			return err
		default:
			return ErrStopped
		}
	}
}

func (actor *Actor) Deliver(env Envelope) { actor.askWake(cmd{kind: "deliver", env: env}) }
func (actor *Actor) Tick()                { actor.askWake(cmd{kind: "tick"}) }
func (actor *Actor) FixedTick()           { actor.askWake(cmd{kind: "tick", fixed: true}) }
func (actor *Actor) Resume()              { actor.send(cmd{kind: "resume"}) }

// Pause and Kill return once the loop has stopped: a cloud loop's session
// token is revoked by then, so the caller's answer can say it is cut off
// (ADR-0059, #1104). The error is a revocation that failed, which leaves
// the session able to reach the hub (#1114). A stopped actor has nothing
// left to cut off (its loop was deleted, which revokes the token, or the
// hub is stopping), so it answers as a loop without an actor does.
func (actor *Actor) Pause() error { return stoppedIsDone(actor.ask(cmd{kind: "pause"})) }
func (actor *Actor) Kill() error  { return stoppedIsDone(actor.ask(cmd{kind: "kill"})) }

func stoppedIsDone(err error) error {
	if errors.Is(err, ErrStopped) {
		return nil
	}
	return err
}

// CapChanged tells the loop a plan cap started or stopped holding: it says
// so in its state, and is let go if its own login's cap lifted (ADR-0047).
func (actor *Actor) CapChanged() { actor.send(cmd{kind: "cap"}) }

// EgressDecided tells the loop an admin decided on a host it asked for: it
// wakes shortly, once for decisions made close together (ADR-0028).
func (actor *Actor) EgressDecided() { actor.send(cmd{kind: "egress"}) }

// TokenChanged tells a cloud loop Rotate token minted it a hub token, or a
// move to another Claude login revoked it: it takes the store's word, and
// wakes if the want of one held it (ADR-0061, #1078).
func (actor *Actor) TokenChanged() { actor.send(cmd{kind: "token"}) }

// CloudGateChanged tells the loop the public address was checked: a cloud
// loop says so in its problems, and wakes if the check let it go
// (ADR-0056). Any other loop ignores it.
func (actor *Actor) CloudGateChanged() { actor.send(cmd{kind: "cloud"}) }

// CloudHandOff tells a cloud loop how its session's SessionStart post
// went: answered with its connections, or refused (ADR-0059).
func (actor *Actor) CloudHandOff(answered bool) {
	actor.send(cmd{kind: "handoff", answered: answered})
}

// Rotate asks the loop to shed its context through the ADR-0022 handoff flow
// at the next quiet boundary, and blocks for the immediate verdict: an error
// means there is no session to rotate. The reason, a store.RotationReason*
// value, is what the handoff turn tells the loop about why.
func (actor *Actor) Rotate(reason string) error {
	return actor.ask(cmd{kind: "rotate", reason: reason})
}

// RefreshEnv tells the loop that an env-var or a github-app connection it
// holds was attached or detached (#640, #1054). A process is spawned with
// its env, so the live one closes at its next quiet boundary, now if it is
// idle and after its turn if not, and the next turn spawns with the new env
// on the same session. A loop with no process reads the env at its next
// wake anyway.
func (actor *Actor) RefreshEnv() {
	actor.send(cmd{kind: "env"})
}

// Rehome asks a bare loop to move into a docker workstation (#624), and
// blocks for the immediate verdict: ErrNotBare, or no docker runtime to move
// onto. A loop with a session moves at the rotation this asks for, after its
// handoff turn; one without moves now, and its next wake is in the
// workstation.
func (actor *Actor) Rehome() error {
	return actor.ask(cmd{kind: "rehome"})
}

// Power runs one of the operator's power controls against the loop's
// workstation and blocks until it is done, so the caller can answer with the
// state it produced rather than a promise (ADR-0021). Serialized onto the
// actor like every other command, which is what keeps it from racing a wake.
func (actor *Actor) Power(verb string) error {
	return actor.ask(cmd{kind: "power", verb: verb})
}
func (actor *Actor) UpdateLoop(loopRecord *store.Loop) {
	actor.send(cmd{kind: "update", loop: loopRecord})
}

// Shutdown stops the actor, killing any live process. Blocks until done;
// an actor already stopped is done.
func (actor *Actor) Shutdown() {
	if actor.send(cmd{kind: "shutdown"}) {
		<-actor.stopped
	}
}

// --- actor loop ---

func (actor *Actor) run() {
	defer close(actor.stopped)
	// commands a process ran when the hub last stopped ended with it
	actor.restoreBackground(context.Background())
	if actor.cloudUnset() {
		actor.openProblem(surface.ProblemNotice{Symptom: store.SymptomCloudSetup, Since: now()})
	}
	actor.publishState()
	// a send_failed problem a previous hub opened had its wake then
	actor.sendWoken = actor.hasProblem(store.SymptomSendFailed)
	actor.watchSends()
	actor.resumeEgressWake(context.Background())
	for {
		select {
		case command := <-actor.cmds:
			if command.kind == "shutdown" {
				actor.handleShutdown()
				return
			}
			actor.handleCmd(command)
			if command.kind == "deliver" || command.kind == "tick" {
				actor.wakeHandled()
			}
		case ev, ok := <-actor.procEvents:
			if !ok {
				actor.handleProcExit()
				continue
			}
			actor.handleEvent(ev)
		case <-actor.idleTimer.C:
			actor.handleIdleTimeout()
		case <-actor.retryTimer.C:
			// a loop holding its work (paused, switched off, model refused)
			// is not retried: what it holds waits for the switch that let it go
			if len(actor.inbox) > 0 && actor.state == StateAsleep && !actor.holdsWork() {
				actor.wake()
			}
		case <-actor.healthTimer.C:
			actor.checkWorkstation()
			actor.healthTimer.Reset(actor.healthInterval())
		case <-actor.downTimer.C:
			actor.downLasted()
		case <-actor.sendTimer.C:
			actor.watchSends()
		case <-actor.dailyCapTimer.C:
			// The timer runs on the monotonic clock and the day turns on the
			// wall clock, so a clock set back fires it early: re-arm it while
			// the cap still holds, or nothing would wake the loop.
			actor.armDailyCap()
			actor.capChanged()
		case <-actor.usageLimitTimer.C:
			actor.usageLimitReset()
		case <-actor.releaseTimer.C:
			actor.releaseDue()
		case <-actor.egressTimer.C:
			actor.egressWaking = false
			// as a message would come, so one that finds the loop paused or
			// capped waits for it
			actor.handleCmd(cmd{kind: "deliver", env: EgressDecidedWake()})
		}
		actor.noteOwed()
	}
}

func (actor *Actor) handleCmd(command cmd) {
	switch command.kind {
	case "deliver":
		if actor.holdsWork() {
			if payload, err := json.Marshal(command.env); err == nil {
				_ = actor.deps.Store.Inbox().Push(context.Background(), actor.loop.ID, string(payload), now())
			}
			return
		}
		actor.enqueue(command.env)
		actor.pump()
	case "tick":
		if actor.holdsWork() {
			actor.cloudTickDropped = actor.cloudTickDropped || actor.cloudHeld() || actor.cloudUnset()
			// a switched-off workstation stays off: ticks are skipped, not
			// queued, so power-on isn't met by a backlog of stale wakes —
			// and the same goes for a refused model and a paused loop
			return
		}
		if actor.state == StateBusy || actor.state == StateWaking {
			if command.fixed {
				// the operator wants a turn from this time on, and the one
				// running began before it: it starts when that one ends
				actor.inbox = latestTickOnly(append(actor.inbox, TickEnvelope(time.Now(), &actor.loop)))
				return
			}
			// mission already being worked; scheduler will reschedule
			return
		}
		actor.enqueue(TickEnvelope(time.Now(), &actor.loop))
		actor.pump()
	case "pause":
		actor.paused = true
		actor.noteWakeFailure("")
		actor.pauseCloud(context.Background())
		actor.endHeldCommands(store.BackgroundEndedPause)
		actor.publishState()
		command.reply <- nil
	case "resume":
		actor.paused = false
		actor.noteWakeFailure("")
		actor.drainStoredInbox()
		actor.publishState()
		actor.pump()
	case "sends":
		actor.watchSends()
	case "egress":
		actor.egressDecided()
	case "cap":
		actor.capChanged()
	case "token":
		actor.tokenChanged(context.Background())
	case "cloud":
		actor.cloudGateChanged()
	case "handoff":
		actor.cloudHandOff(command.answered)
	case "acknowledge":
		command.cleared <- actor.acknowledge(command.symptom)
	case "power":
		command.reply <- actor.power(command.verb)
	case "rotate":
		command.reply <- actor.requestRotation(command.reason)
	case "env":
		actor.refreshEnv()
	case "rehome":
		command.reply <- actor.requestRehome()
		actor.publishState()
	case "kill":
		actor.noteWakeFailure("")
		err := actor.cutOffCloud(context.Background(), "kill", store.EndReasonKilled, true)
		if actor.proc != nil {
			actor.killProc(killedByOperator)
			// exit handled via procEvents close
		}
		command.reply <- err
	case "update":
		login := actor.login()
		token := actor.loop // keep runtime-only fields
		actor.loop = *command.loop
		actor.loop.CurrentSessionID = token.CurrentSessionID
		actor.loop.WorkstationOff = token.WorkstationOff // power intent is the actor's, not the editor's
		// likewise a rotation in flight: an edit carries the row as it was
		// read, which may already be a wake behind the actor
		actor.loop.RotatePending = token.RotatePending
		actor.loop.HandoffNote = token.HandoffNote
		// and the prompt the live session runs, for the same reason: the
		// edit's own row is what the next wake must be compared against,
		// but only the actor knows what it last spawned with (#162)
		actor.loop.PromptHash = token.PromptHash
		// and the background commands, which only the actor follows (#1709)
		actor.loop.BackgroundRunning = token.BackgroundRunning
		actor.loop.BackgroundEnded = token.BackgroundEnded
		actor.loop.BackgroundEndedBy = token.BackgroundEndedBy
		// and a cloud loop's hub token, which a kill revokes and Rotate
		// token tells the actor of: the edit's row may carry one already
		// revoked
		actor.loop.HubMCPToken, actor.loop.HasHubToken, actor.loop.HubTokenHash = token.HubMCPToken, token.HasHubToken, token.HubTokenHash
		// and where the loop runs: no edit changes it, and a rehome the
		// actor made after the edit read its row must not be undone (#624)
		actor.loop.Runtime, actor.loop.WorkspaceMode, actor.loop.WorkspacePath = token.Runtime, token.WorkspaceMode, token.WorkspacePath
		actor.loop.RepoPath, actor.loop.WorktreePath, actor.loop.Branch = token.RepoPath, token.WorktreePath, token.Branch
		actor.loop.MemMB, actor.loop.CPUs = token.MemMB, token.CPUs
		actor.paused = actor.loop.Status == store.StatusPaused
		actor.loginMoved(login)
		actor.loop.Containment = actor.storedContainment(command.loop.Containment, token.Containment)
		if actor.loop.Containment != token.Containment {
			actor.containmentChanged()
		}
		if token.ModelRefusal != "" && actor.loop.ModelRefusal == "" {
			// An edit of the model cleared the refusal in the same statement:
			// a new model, or the same one saved again, since access may have
			// been granted since. The next turn is its check, so take it now
			// rather than at the next tick: whatever waited meanwhile, or a
			// tick when nothing did (#289). An edit whose row was read before
			// the refusal was recorded carries none either; it costs one free
			// check, which refuses again if nothing changed. Either way the
			// row is written to match, so the API and the loop agree.
			if err := actor.deps.Store.Loops().SetModelRefusal(context.Background(),
				actor.loop.ID, actor.loop.Model, "", now()); err != nil {
				actor.log().Error("clear model refusal", "err", err)
			}
			actor.storeHubEvent("model_retry", fmt.Sprintf(`{"model":%q}`, actor.loop.Model))
			if !actor.paused && !actor.loop.WorkstationOff {
				actor.drainStoredInbox()
				if len(actor.inbox) == 0 {
					actor.enqueue(TickEnvelope(time.Now(), &actor.loop))
				}
			}
			actor.publishState()
			actor.pump()
			return
		}
		// a cloud loop's edit may have set its repo or environment, which
		// lets a loop held for its setup go
		if actor.loop.Runtime == store.RuntimeCloud {
			actor.cloudSetupChanged()
		}
		// the edit may have set, raised or removed the loop's daily cap, or
		// moved it to another Claude login's plan cap: one that no longer
		// holds lets it go, as a lifted plan cap does
		actor.armDailyCap()
		actor.capChanged()
	}
}

// holdsWork reports that the loop is not taking turns — paused, its
// workstation switched off, its model refused, its login capped, or a cloud
// loop's public address not lately passing its check — so a message is
// stored until it can be heard and a tick is skipped.
func (actor *Actor) holdsWork() bool {
	return actor.paused || actor.loop.WorkstationOff || actor.loop.ModelRefusal != "" || actor.held()
}

// capped reports whether the plan cap of the loop's Claude login, or the
// loop's own daily cap, holds now. It is asked at every boundary rather
// than told, so a turn whose own usage report crossed a threshold, or whose
// cost reached the loop's cap, stops the next turn from starting (ADR-0047).
// A lifted loop still waiting for its slot (liftCap) counts as capped.
func (actor *Actor) capped() bool {
	return actor.capHolds() || actor.releaseAt > now()
}

// capHolds reports whether a cap itself holds the loop, apart from a slot
// a lift gave it to wait for.
func (actor *Actor) capHolds() bool {
	return actor.deps.PlanCap != nil && actor.deps.PlanCap.Holds(actor.login(), now()) || actor.dailyCapUntil() > 0 ||
		actor.usageLimited()
}

// held reports whether a cap stops the loop's next turn, its login's plan
// cap or its own daily one, or for a cloud loop its public address
// (cloudHeld) or its own setup unfinished (cloudUnset).
func (actor *Actor) held() bool { return actor.capped() || actor.cloudHeld() || actor.cloudUnset() }

// capChanged follows the plan cap starting or stopping to hold. A lift
// lets the loop go with whatever waited meanwhile, at the slot the hub's
// Release gives it, so the loops one reset lets go don't all start their
// turns at once; until its slot the loop stays capped. A loop nothing
// waited for takes no turn at the lift: the ticks it missed were dropped,
// and it wakes at its next one, as if it had slept through the hold
// (ADR-0047, #1982). A cap that lifts before the turn it caught has ended
// needs nothing more: that turn's end goes on to the queue as usual.
func (actor *Actor) capChanged() { actor.liftCap(false) }

// liftCap is capChanged. atOnce lets a lifted loop go now rather than at
// its slot: the operator continued that one loop.
func (actor *Actor) liftCap(atOnce bool) {
	if actor.capHolds() {
		actor.wasCapped = true
		// a slot it was waiting for is lost: the next lift gives a new one
		actor.releaseAt = 0
		if actor.releaseTimer != nil {
			actor.releaseTimer.Stop()
		}
		// a command's exit would start a turn the cap forbids
		actor.endHeldCommands(store.BackgroundEndedCap)
		actor.publishState()
		actor.pump()
		return
	}
	if actor.wasCapped && actor.releaseAt == 0 && !atOnce && !actor.holdsWork() && actor.workWaiting() {
		if slot := actor.deps.Release.Slot(now()); slot > now() {
			actor.releaseAt = slot
			actor.releaseTimer.Reset(time.Duration(slot-now()) * time.Millisecond)
			actor.publishState()
			return
		}
	}
	if actor.releaseAt > now() {
		// a re-check while it waits for its slot
		actor.publishState()
		return
	}
	lifted := actor.wasCapped
	actor.wasCapped, actor.releaseAt = false, 0
	if lifted && !actor.holdsWork() {
		actor.drainStoredInbox()
		if !actor.workWaiting() {
			// a tick queued before the hold took the loop is a missed
			// tick too
			actor.inbox = slices.DeleteFunc(actor.inbox, func(env Envelope) bool { return env.Trigger == store.TriggerTick })
		}
	}
	actor.publishState()
	actor.pump()
}

// releaseDue lets the loop go at its slot. A timer that fires early, on a
// clock set back, is re-armed for the rest.
func (actor *Actor) releaseDue() {
	if rest := actor.releaseAt - now(); rest > 0 {
		actor.releaseTimer.Reset(time.Duration(rest) * time.Millisecond)
		return
	}
	actor.capChanged()
}

// workWaiting reports whether anything but a tick waits for the loop's
// next turn: a message in its queue or in the stored inbox. A stored inbox
// it can't read counts as waiting, so the loop goes and the drain retries.
func (actor *Actor) workWaiting() bool {
	if slices.ContainsFunc(actor.inbox, func(env Envelope) bool { return env.Trigger != store.TriggerTick }) {
		return true
	}
	waiting, err := actor.deps.Store.Inbox().Waiting(context.Background(), actor.loop.ID)
	if err != nil {
		actor.log().Error("inbox waiting", "err", err)
		return true
	}
	return waiting
}

// ReleaseAt returns the slot a lifted loop waits for before its first
// turn, as last published: 0 while it waits for none (safe from any
// goroutine).
func (actor *Actor) ReleaseAt() int64 { return actor.releaseSnap.Load() }

// drainStoredInbox re-queues the messages that arrived while the loop was
// not accepting work — paused, its workstation switched off, its model
// refused, its login capped, or a cloud loop's address held. Whatever was
// said to the loop meanwhile is said again the moment it can hear it.
func (actor *Actor) drainStoredInbox() {
	envs, err := actor.deps.Store.Inbox().Drain(context.Background(), actor.loop.ID)
	if err != nil {
		actor.log().Error("inbox drain", "err", err)
		return
	}
	for _, raw := range envs {
		var env Envelope
		if json.Unmarshal([]byte(raw), &env) == nil {
			actor.enqueue(env)
		}
	}
}

// correctWaiting applies a correction to the envelope of the message it
// corrects while that one still waits for a turn, and reports whether it
// did. An edit puts the new words in place of the old, and a deletion takes
// the message out, so the loop reads the message once, as it now stands,
// and no turn is spent on the correction. Once a turn has taken the
// message, the correction is queued as a message of its own (ADR-0055,
// #811).
func (actor *Actor) correctWaiting(correction Correction) bool {
	i := slices.IndexFunc(actor.inbox, func(env Envelope) bool { return env.Ref == correction.Ref })
	if i < 0 || (correction.Kind != store.EditDeleted && correction.Text == "") {
		return false
	}
	if correction.Kind == store.EditDeleted {
		actor.inbox = slices.Delete(actor.inbox, i, i+1)
	} else {
		actor.inbox[i].Text = correction.Text
	}
	return true
}

func (actor *Actor) enqueue(env Envelope) {
	if (actor.loginRejected || actor.hubUnreachable) && env.Trigger == store.TriggerTick {
		// every tick of an outage would otherwise reach the first turn
		// that authenticates, as a burst of stale wakes (#420)
		actor.inbox = latestTickOnly(append(actor.inbox, env))
		return
	}
	if env.Corrects != nil && actor.correctWaiting(*env.Corrects) {
		return
	}
	if len(actor.inbox) >= maxInbox {
		actor.log().Warn("inbox overflow, dropping oldest")
		actor.inbox = actor.inbox[1:]
	}
	actor.inbox = append(actor.inbox, env)
}

// pump advances the state machine when there is queued work.
func (actor *Actor) pump() {
	if len(actor.inbox) == 0 || actor.loop.WorkstationOff || actor.loop.ModelRefusal != "" || actor.held() {
		return
	}
	switch actor.state {
	case StateAsleep:
		if actor.hasWork() {
			actor.wake()
		}
	case StateIdle:
		if actor.hasWork() {
			actor.startTurn()
		}
	case StateWaking, StateBusy, StateDraining:
		// queued; picked up on init / result / exit respectively
	}
}

func (actor *Actor) wake() {
	ctx := context.Background()
	actor.moveTried = true
	// the thresholds this wake will judge its turns by, read once
	actor.armPct, actor.forcePct = RotationThresholds(ctx, actor.deps.Store.Settings(), actor.log())
	if actor.loop.CurrentSessionID != "" && actor.loop.CurrentSessionID == actor.unwritten {
		// nothing to resume: end the id and begin another, as a hold of a
		// first spawn does (#1163)
		_ = actor.deps.Store.Sessions().End(ctx, actor.unwritten, store.EndReasonCrash, now())
		actor.loop.CurrentSessionID = ""
	}
	fresh := actor.loop.CurrentSessionID == ""
	prompt := actor.renderPrompt()
	if fresh {
		actor.mintSession(ctx)
	}
	actor.reconcilePrompt(ctx, fresh, prompt)
	// The loop's connections are read fresh each wake, so an edit lands on
	// the next wake. A read failure fails closed: a loop running without its
	// expected credentials or servers could act on the wrong ones.
	connections, err := actor.deps.Store.Connections().ListByLoop(ctx, actor.loop.ID)
	actor.envStale = false
	if err != nil {
		actor.log().Error("workstation not ready", "err", err)
		actor.setWorkstationDown(DownReasonUnreachable, err.Error())
		actor.crashBackoff()
		return
	}
	spec := actor.wakeSpec(fresh, prompt.System, connections)
	actor.spawnModel = spec.Model

	loopRuntime := actor.deps.runtimeFor(actor.loop.Runtime)
	if loopRuntime == nil {
		actor.log().Error("workstation not ready", "err", fmt.Errorf("no %q runtime available", actor.loop.Runtime))
		actor.setWorkstationDown(DownReasonUnreachable, fmt.Sprintf("no %q runtime available", actor.loop.Runtime))
		actor.crashBackoff()
		return
	}
	if actor.loop.Runtime == store.RuntimeCloud {
		// checked again at each start, whatever wrote the row: the repo and
		// branch go into the start's git commands and argv (ADR-0061)
		setup := store.CloudSetup{Repo: actor.loop.CloudRepo, Branch: actor.loop.CloudBranch,
			Repos: actor.loop.CloudRepos, EnvironmentID: actor.loop.CloudEnvironmentID}
		if err := setup.Check(); err != nil {
			actor.log().Error("workstation not ready", "err", err)
			actor.setWorkstationDown(DownReasonUnreachable, err.Error())
			actor.crashBackoff()
			return
		}
	}
	system := map[string]string{}
	if needsClaudeToken(loopRuntime) {
		token, err := actor.claudeToken(ctx)
		switch {
		case err != nil:
			actor.log().Error("workstation not ready", "err", err)
			actor.setWorkstationDown(DownReasonUnreachable, err.Error())
			actor.crashBackoff()
			return
		case token == "":
			actor.setWorkstationDown(DownReasonUnauthenticated, noClaudeTokenDetail(actor.login()))
			actor.crashBackoff()
			return
		}
		proxy := actor.claudeProxyURL()
		if proxy == "" {
			actor.setWorkstationDown(DownReasonUnreachable, "the hub has no loop listener for the workstation to reach the Claude proxy on")
			actor.crashBackoff()
			return
		}
		// claude asks the hub for every model request, and logs in with
		// the loop's own hub token, which the proxy swaps for the hub's
		// Claude token; no Claude credential enters the workstation
		system["ANTHROPIC_BASE_URL"] = proxy
		system["CLAUDE_CODE_OAUTH_TOKEN"] = actor.loop.HubMCPToken
		// claude also calls api.anthropic.com directly, past the base URL,
		// with that token as its bearer (bootstrap, evals, event logging);
		// it makes none of those calls with this set, so the hub token goes
		// to the proxy alone (FIDELITY.md)
		system["CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"] = "1"
	}
	actor.githubEnv(system, loopRuntime.Kind(), connections)
	spec.Env = buildExecEnv(system, connections)
	if loopRuntime.Kind() != store.RuntimeCloud {
		spec.Env = actor.traceEnv(ctx, loopRuntime, spec.Env)
	}
	// The loop still reads its pre-wake state while Ensure builds or pulls
	// the workstation, so this is the only sign that a wake is under way.
	actor.ensureSnap.Store(true)
	err = actor.ensure(ctx, loopRuntime, spec)
	actor.ensureSnap.Store(false)
	if err != nil {
		actor.log().Error("workstation not ready", "err", err)
		actor.setWorkstationDown(DownReasonUnreachable, err.Error())
		actor.crashBackoff()
		return
	}
	actor.carryMemory(ctx, loopRuntime)
	actor.carrySkills(ctx, loopRuntime, spec.WorkDir)
	proc, err := loopRuntime.Start(ctx, spec)
	if err != nil {
		actor.log().Error("spawn failed", "err", err)
		actor.setWorkstationDown(DownReasonUnreachable, err.Error())
		actor.crashBackoff()
		return
	}
	actor.setWorkstationUp()
	actor.proc = proc
	actor.procEvents = proc.Events()
	actor.freshSpawn = fresh
	actor.rotated = false
	actor.sawInit = false
	actor.state = StateWaking
	_ = actor.deps.Store.Loops().SetRuntime(ctx, actor.loop.ID, actor.loop.CurrentSessionID, proc.PID())
	actor.storeHubEvent("proc_spawn", fmt.Sprintf(`{"pid":%d,"resume":%v}`, proc.PID(), !fresh))
	actor.publishState()
	// The CLI emits nothing (not even init) until the first user message, so
	// send queued work immediately rather than waiting for init.
	if len(actor.inbox) > 0 {
		actor.startTurn()
	} else if actor.rotateAsked != "" {
		// woken for nothing but an operator-asked rotation: the handoff
		// turn is the session's only business
		actor.startHandoffTurn()
	}
}

// mintSession gives the loop a fresh claude session id. The id is ours to
// choose (claude accepts --session-id), so it is recorded before the process
// exists. A spawn failure leaves it standing, and the next wake ends it if
// it is still unwritten. A fresh session starts with no doing: the one
// standing was the last session's, and the row shows none until this one
// sets its own (#1284).
func (actor *Actor) mintSession(ctx context.Context) {
	sessionID := newUUID()
	actor.loop.CurrentSessionID = sessionID
	if actor.loop.Runtime != store.RuntimeCloud {
		actor.unwritten = sessionID
	}
	hubServer := claude.HubMCPServer
	actor.hubServer, actor.hubServerOf = hubServer, sessionID
	_ = actor.deps.Store.Sessions().Create(ctx, &store.Session{
		ID:           sessionID,
		LoopID:       actor.loop.ID,
		StartedAt:    now(),
		HubMCPServer: hubServer,
	})
	actor.setDoing("")
}

// hubMCPServer is the name the hub's own MCP server has in the loop's
// current session: the name the session was born with, which every resume
// keeps, since its history calls the hub's tools by it and no session is
// given both (ADR-0074). A session the hub has no name recorded for was
// made before the record, so under the old name. A cloud session has the
// servers its environment's setup script wrote instead (ADR-0061), which
// keeps the old name until the operator pastes the script again; its
// session's name here is never read, since nothing spawns it with an
// --mcp-config and its init reports no servers.
func (actor *Actor) hubMCPServer() string {
	sessionID := actor.loop.CurrentSessionID
	if sessionID == "" {
		return claude.HubMCPServer
	}
	if actor.hubServerOf == sessionID {
		return actor.hubServer
	}
	hubServer := claude.LegacyHubMCPServer
	session, err := actor.deps.Store.Sessions().Get(context.Background(), sessionID)
	switch {
	case err == nil && session.HubMCPServer != "":
		hubServer = session.HubMCPServer
	case err != nil && !errors.Is(err, store.ErrNotFound):
		actor.log().Warn("could not read the session's MCP server name; taking the old one", "session", sessionID, "err", err)
		return hubServer
	}
	actor.hubServer, actor.hubServerOf = hubServer, sessionID
	return hubServer
}

// renderPrompt resolves this wake's system prompt, falling back to an empty
// render when nothing wired the dep (tier-1 tests that never spawn).
func (actor *Actor) renderPrompt() Prompt {
	if actor.deps.RenderPrompt == nil {
		return Prompt{}
	}
	return actor.deps.RenderPrompt(&actor.loop)
}

// promptOutcome is what a wake owes a session, given the prompt it rendered
// and the hash of the one the session was created with.
type promptOutcome int

const (
	// promptUnchanged: the session is running this wake's prompt already.
	promptUnchanged promptOutcome = iota
	// promptAdopt: record this wake's prompt as the session's, silently.
	promptAdopt
	// promptChanged: the session is running something else; tell the loop.
	promptChanged
)

// decidePrompt is the whole comparison, kept separate from the wake so its
// three cases can be pinned. The one that is not obvious is the empty known
// hash: a session created before Rulo recorded hashes at all — which is
// every loop in a running fleet the day the column ships. What that session
// was created with is unknowable, so the honest move is to adopt this wake's
// prompt as its baseline and say nothing, rather than announce a change
// Rulo could not describe. Returning promptUnchanged instead would be the
// trap: the loop would never start being tracked, and the first rule saved
// after the migration would go unannounced exactly as #162 describes.
func decidePrompt(fresh bool, known, rendered string) promptOutcome {
	switch {
	case fresh, known == "":
		return promptAdopt
	case known == rendered:
		return promptUnchanged
	default:
		return promptChanged
	}
}

// reconcilePrompt decides what this wake owes a session whose system prompt
// may no longer be the one Rulo would write today.
//
// A fresh session is spawned with the rendered prompt, so recording its hash
// is the whole job. A resumed one keeps the prompt it was created with
// whatever this spawn passes (#162): when the two differ, the loop is told in
// the transcript — the only place a running session can still be reached —
// which is what binds it to the new text from its very next turn (ADR-0024).
//
// Telling it is the whole answer; nothing is rotated to chase the system
// prompt itself. That was weighed and rejected: every fleet change is a
// prompt change for every loop, so arming a rotation on one would charge the
// whole fleet a handoff turn each time a loop, an owner or a rule is edited,
// to buy nothing the note has not already bought. The prompt catches up at
// whatever rotation the loop was going to have anyway, since every fresh
// session is spawned with the prompt rendered at that wake.
//
// On a change the hash is left stale until the note is actually delivered: a
// wake that spawns and dies before its turn must owe the note again, not
// consider it paid.
func (actor *Actor) reconcilePrompt(ctx context.Context, fresh bool, prompt Prompt) {
	hash := PromptHash(prompt.System)
	switch decidePrompt(fresh, actor.loop.PromptHash, hash) {
	case promptAdopt:
		actor.promptDelta = ""
		actor.setPromptHash(ctx, hash)
	case promptChanged:
		actor.promptDelta = prompt.StandingChange
		actor.promptHash = hash
	}
}

// setPromptHash records the prompt a session is running with, in memory and
// in the store. Best effort like the other runtime writes: a failed write
// costs a redundant note and rotation on the next wake, never a missed one.
func (actor *Actor) setPromptHash(ctx context.Context, hash string) {
	actor.loop.PromptHash = hash
	actor.promptHash = ""
	if err := actor.deps.Store.Loops().SetPromptHash(ctx, actor.loop.ID, hash); err != nil {
		actor.log().Error("persist prompt hash", "err", err)
	}
}

// collectSendFailures gathers the loop's own messages that never arrived and
// that this turn tells it of: news it has not had, and reminders of what it
// has neither resent nor dismissed (#154, #561). A send is immediate and its
// outcome lands after the turn that made it ended, so the next turn is the
// first moment the sender can be told.
//
// Read before every turn, as reactions are, so a reminder is a turn's and
// not a wake's. No failure wakes a loop: an outage is many failures, and one
// wake each is a storm (ADR-0026), so the news waits for whatever turn comes
// next.
func (actor *Actor) collectSendFailures(ctx context.Context) {
	lost, err := actor.deps.Store.Messages().SendFailuresToTell(ctx, actor.loop.ID)
	if err != nil {
		// The turn is not worth failing over news about an old message; the
		// rows keep their counts and the next turn tries again.
		actor.log().Error("collect send failures", "err", err)
		return
	}
	if len(lost) == 0 {
		actor.sendFailure, actor.sendFailureIDs = nil, nil
		return
	}
	env := SendFailureEnvelope(time.Now(), lost)
	actor.sendFailure = &env
	actor.sendFailureIDs = make([]int64, 0, len(lost))
	for _, message := range lost {
		actor.sendFailureIDs = append(actor.sendFailureIDs, message.ID)
	}
}

// collectReactions gathers the reactions to the loop's messages that it has
// not been told of, for the next turn to carry (ADR-0040). Read before every
// turn, not once a wake: a reaction rides with the next turn, whatever woke
// it.
func (actor *Actor) collectReactions(ctx context.Context) {
	actor.reactionNote, actor.reactionIDs = nil, nil
	untold, err := actor.deps.Store.Reactions().Untold(ctx, actor.loop.ID)
	if err != nil {
		// Not worth a turn: the rows stay untold and the next turn tries
		// again.
		actor.log().Error("collect reactions", "err", err)
		return
	}
	told := make([]ToldReaction, 0, len(untold))
	ids := make([]int64, 0, len(untold))
	messages := map[int64]*store.Message{}
	for _, reaction := range untold {
		message, ok := messages[reaction.MessageID]
		if !ok {
			if message, err = actor.deps.Store.Messages().Get(ctx, reaction.MessageID); err != nil {
				actor.log().Error("collect reactions", "message", reaction.MessageID, "err", err)
				continue
			}
			messages[reaction.MessageID] = message
		}
		told = append(told, ToldReaction{Reactor: reaction.Reactor, Emoji: reaction.Emoji, Message: message})
		ids = append(ids, reaction.ID)
	}
	if len(told) == 0 {
		return
	}
	env := ReactionsEnvelope(time.Now(), told)
	actor.reactionNote, actor.reactionIDs = &env, ids
}

// collectPolls gathers the votes in the loop's polls and the closes it has
// not been told of, for the next turn to carry (ADR-0041). Read before
// every turn, as reactions are: both ride with the next turn, whatever
// woke it.
func (actor *Actor) collectPolls(ctx context.Context) {
	actor.pollNote, actor.pollVoteIDs, actor.pollCloseIDs = nil, nil, nil
	polls := actor.deps.Store.Polls()
	untold, err := polls.UntoldVotes(ctx, actor.loop.ID)
	if err != nil {
		// Not worth a turn: the rows stay untold and the next turn tries
		// again.
		actor.log().Error("collect votes", "err", err)
		return
	}
	closed, err := polls.UntoldCloses(ctx, actor.loop.ID)
	if err != nil {
		actor.log().Error("collect poll closes", "err", err)
		return
	}
	ballots := map[int64]*store.Poll{}
	for _, poll := range closed {
		ballots[poll.MessageID] = poll
	}
	messages := map[int64]*store.Message{}
	lookup := func(pollID int64) (*store.Poll, *store.Message, bool) {
		poll, ok := ballots[pollID]
		if !ok {
			if poll, err = polls.Get(ctx, pollID); err != nil {
				actor.log().Error("collect votes", "poll", pollID, "err", err)
				return nil, nil, false
			}
			ballots[pollID] = poll
		}
		message, ok := messages[pollID]
		if !ok {
			if message, err = actor.deps.Store.Messages().Get(ctx, pollID); err != nil {
				actor.log().Error("collect votes", "message", pollID, "err", err)
				return nil, nil, false
			}
			messages[pollID] = message
		}
		return poll, message, true
	}
	var votes []ToldVote
	var voteIDs []int64
	for _, vote := range untold {
		poll, message, ok := lookup(vote.PollID)
		if !ok {
			continue
		}
		votes = append(votes, ToldVote{Voter: vote.Voter, Choice: vote.Choice, Poll: poll, Message: message})
		voteIDs = append(voteIDs, vote.ID)
	}
	var closes []ToldClose
	var closeIDs []int64
	for _, poll := range closed {
		_, message, ok := lookup(poll.MessageID)
		if !ok {
			continue
		}
		all, err := polls.Votes(ctx, []int64{poll.MessageID})
		if err != nil {
			actor.log().Error("collect poll closes", "poll", poll.MessageID, "err", err)
			continue
		}
		closes = append(closes, ToldClose{Poll: poll, Message: message, Votes: all})
		closeIDs = append(closeIDs, poll.MessageID)
	}
	if len(votes) == 0 && len(closes) == 0 {
		return
	}
	env := PollsEnvelope(time.Now(), votes, closes)
	actor.pollNote, actor.pollVoteIDs, actor.pollCloseIDs = &env, voteIDs, closeIDs
}

// collectEgressOutcomes gathers what came of the loop's egress asks that it
// has not been told of, for the next turn to carry (ADR-0028). Read before
// every turn, as reactions are.
func (actor *Actor) collectEgressOutcomes(ctx context.Context) {
	outcomes, err := actor.deps.Store.EgressRequests().Untold(ctx, actor.loop.ID)
	if err != nil {
		// Not worth a turn: the rows stay untold and the next turn tries
		// again.
		actor.log().Error("collect egress outcomes", "err", err)
	}
	actor.egressOutcomes = outcomes
}

// egressNote tells the loop what came of its egress asks, nil when there is
// nothing to tell. It is written as the turn starts, not when the outcomes
// are collected: the wake in between may be what hands the proxy the list.
func (actor *Actor) egressNote() *Envelope {
	if len(actor.egressOutcomes) == 0 {
		return nil
	}
	told := make([]ToldEgress, 0, len(actor.egressOutcomes))
	for _, outcome := range actor.egressOutcomes {
		reach := EgressOpen
		if outcome.State == store.EgressRequestAllowed && actor.deps.EgressReach != nil {
			reach = actor.deps.EgressReach(context.Background(), &actor.loop, outcome.Host)
		}
		told = append(told, ToldEgress{EgressOutcome: outcome, Reach: reach})
	}
	env := EgressEnvelope(time.Now(), told)
	return &env
}

// egressDecided wakes the loop egressDecidedWait after the first decision it
// has not been told of, so an admin going through its requests wakes it
// once.
func (actor *Actor) egressDecided() {
	if !actor.egressWaking {
		actor.egressWaking = true
		actor.egressTimer.Reset(egressDecidedWait)
	}
}

// resumeEgressWake gives a loop the wake a hub that stopped still owed it.
func (actor *Actor) resumeEgressWake(ctx context.Context) {
	actor.collectEgressOutcomes(ctx)
	if slices.ContainsFunc(actor.egressOutcomes, func(outcome store.EgressOutcome) bool {
		return outcome.State != store.EgressRequestWithdrawn
	}) {
		actor.egressDecided()
	}
}

// hasWork reports whether the inbox holds anything to start a turn on. It
// collects the reactions, votes, egress outcomes and failed sends the turn
// would carry first, and drops the wakes that came for one when none is left
// to tell: a reaction removed before the loop heard of it is never told
// (ADR-0040), and a wake with nothing to say is no turn.
func (actor *Actor) hasWork() bool {
	actor.collectReactions(context.Background())
	actor.collectPolls(context.Background())
	actor.collectEgressOutcomes(context.Background())
	actor.collectSendFailures(context.Background())
	if actor.reactionNote == nil && actor.pollNote == nil && actor.sendFailure == nil && len(actor.egressOutcomes) == 0 {
		actor.inbox = slices.DeleteFunc(actor.inbox, Envelope.wakeOnly)
	}
	return len(actor.inbox) > 0
}

// putFiles copies the batch's attachments into the workstation before the
// turn reads them (#123), and returns a note naming any it could not. The
// turn goes ahead either way: the words arrived even if a file did not.
func (actor *Actor) putFiles(batch []Envelope) string {
	loopRuntime := actor.deps.runtimeFor(actor.loop.Runtime)
	var failed []string
	for _, env := range batch {
		for _, file := range env.Files {
			var err error
			if loopRuntime == nil {
				err = fmt.Errorf("no %q runtime available", actor.loop.Runtime)
			} else {
				err = loopRuntime.PutFile(context.Background(), actor.loop.ID, file.From, file.To)
			}
			if err != nil {
				actor.log().Warn("attachment not copied in", "path", file.To, "err", err)
				failed = append(failed, file.To)
			}
		}
	}
	return FilesNotCopiedNote(failed)
}

// wakeSpec describes this wake to the runtime. The system prompt is passed in
// rather than rendered here: wake compares it with the one the session was
// created with first, and both must be the same text (#162).
func (actor *Actor) wakeSpec(fresh bool, prompt string, connections []*store.Connection) runtime.Spec {
	spec := runtime.Spec{
		LoopID:             actor.loop.ID,
		LoopName:           actor.loop.Name,
		WorkDir:            actor.loop.WorkspacePath,
		Model:              actor.loop.Model,
		Effort:             actor.loop.Effort,
		NoSubagents:        actor.loop.Subagents == store.SubagentsOff,
		Image:              actor.loop.Image,
		MemMB:              actor.loop.MemMB,
		CPUs:               actor.loop.CPUs,
		Containment:        actor.loop.Containment,
		AppendSystemPrompt: prompt,
		PartialMessages:    actor.deps.PartialMessages,
	}
	if actor.loop.Runtime == store.RuntimeCloud {
		// no token: the session reaches the hub on the environment's
		// secret, and runs under the account of the loop's login
		spec.Cloud = runtime.CloudStart{
			Repo: actor.loop.CloudRepo, Branch: actor.loop.CloudBranch, EnvironmentID: actor.loop.CloudEnvironmentID,
			Login: actor.login(), Loop: actor.loop.Name,
		}
	}
	if actor.deps.MCPEndpoint != nil && actor.loop.HubMCPToken != "" {
		if url := actor.deps.MCPEndpoint(&actor.loop); url != "" {
			spec.MCPConfig = claude.MCPConfigJSON(actor.hubMCPServer(), url, actor.loop.HubMCPToken,
				mcpServers(connections, actor.loop.Runtime, url, actor.loop.HubMCPToken))
		}
	}
	if fresh {
		spec.SessionID = actor.loop.CurrentSessionID
		spec.Rotated = actor.rotated
	} else {
		spec.ResumeID = actor.loop.CurrentSessionID
	}
	return spec
}

// startTurn sends the queue's oldest conversation as one batched user
// message — never more than one conversation per turn, so a private and a
// group exchange cannot blend into one answer (ADR-0026). Whatever else is
// queued stays put and runs as the following turns. Past the force ceiling
// the handoff turn runs first and the queue is delivered to the fresh
// session after rotation.
func (actor *Actor) startTurn() {
	if actor.needsForcedRotation() {
		actor.startHandoffTurn()
		return
	}
	key := actor.inbox[0].conversationKey()
	var batch, rest []Envelope
	for _, env := range actor.inbox {
		if env.conversationKey() == key {
			batch = append(batch, env)
		} else {
			rest = append(rest, env)
		}
	}
	actor.inbox = rest
	actor.collectSendFailures(context.Background())
	actor.sendBatch(batch)
}

// needsForcedRotation reports whether the context is past the force ceiling.
// Rotation then stops waiting for a quiet boundary: a loop that is never idle
// must still not ride into the CLI's end-of-window compaction.
func (actor *Actor) needsForcedRotation() bool {
	if actor.handoffTurn || actor.fillPct == 0 {
		return false
	}
	return actor.fillPct >= actor.forcePct
}

// requestRotation latches an operator-asked rotation: ADR-0022's handoff
// flow, on demand instead of at a fill threshold. Queued work still runs
// first — the handoff turn takes the next quiet boundary — while an idle
// loop rotates now, and an asleep one is woken just to write its note.
// Two asks before that boundary are one rotation, told the stronger reason.
func (actor *Actor) requestRotation(reason string) error {
	if actor.loop.CurrentSessionID == "" {
		return fmt.Errorf("the loop has no session to rotate")
	}
	if rotationPrecedence[reason] > rotationPrecedence[actor.rotateAsked] {
		actor.rotateAsked = reason
	}
	if actor.paused || actor.loop.WorkstationOff || actor.held() || len(actor.inbox) > 0 {
		return nil // latched; the next quiet boundary takes it
	}
	switch actor.state {
	case StateIdle:
		actor.startHandoffTurn()
	case StateAsleep:
		actor.wake()
	}
	return nil
}

// requestRehome is Rehome in the actor's goroutine.
func (actor *Actor) requestRehome() error {
	if actor.loop.Runtime != store.RuntimeBare && actor.loop.Runtime != "" {
		return ErrNotBare
	}
	if actor.deps.runtimeFor(store.RuntimeDocker) == nil {
		return fmt.Errorf("no %q runtime available", store.RuntimeDocker)
	}
	if actor.loop.CurrentSessionID != "" {
		return actor.requestRotation(store.RotationReasonRehome)
	}
	// no session to hand off from: the move is all there is to do
	actor.loop.RotateReason = store.RotationReasonRehome
	actor.moveIntoWorkstation()
	if actor.loop.Runtime != store.RuntimeDocker {
		return fmt.Errorf("the loop could not be moved; see the hub log")
	}
	// recorded as a handoff's reason is, and spent the same way by the first
	// turn that completes, which runs in the workstation: a restart before
	// then must know the machine was never built (#639)
	actor.handoffReason = store.RotationReasonRehome
	actor.setRotationState(false, actor.handoffNote)
	return nil
}

// moveIntoWorkstation makes the loop a docker one, at the boundary between
// the session it ran on the host and the one it will run in the workstation.
// A move the store refuses leaves the loop on the host, where the rotation
// still lands; the operator can ask again.
func (actor *Actor) moveIntoWorkstation() {
	if !rehomeDue(&actor.loop) {
		return
	}
	left, err := rehome(context.Background(), &actor.deps, &actor.loop)
	if err != nil {
		actor.log().Error("rehome", "err", err)
		actor.storeHubEvent("rehome_failed", fmt.Sprintf(`{"error":%q}`, err.Error()))
		return
	}
	// the host was up; the workstation has never been built, and its first
	// wake builds it, so until then it is unprovisioned, not lost (#639)
	actor.wsEverUp = false
	actor.log().Info("rehomed into a docker workstation", "left", left)
	actor.storeHubEvent("rehomed", fmt.Sprintf(`{"runtime":%q,"left":%q}`, store.RuntimeDocker, left))
	actor.publishState()
}

// rotationPrecedence ranks the reasons a rotation is taken for, so a
// rotation with more than one is told the one that matters most to the note.
// A rewritten mission outranks everything else: the successor starts under
// instructions the note has to be judged against. A revoked credential
// outranks a replaced one, because the successor runs without it. Either
// outranks the operator's plain ask, because its note is told to leave
// credentials out. Each outranks the fill threshold, which a rotation that
// was asked for sheds anyway. A rehome outranks them all: whatever else the
// note says, the successor wakes on another machine, and its note has to be
// written knowing that.
var rotationPrecedence = map[string]int{
	store.RotationReasonFill:       1,
	store.RotationReasonOperator:   2,
	store.RotationReasonConnection: 3,
	store.RotationReasonRevoke:     4,
	store.RotationReasonMission:    5,
	store.RotationReasonRehome:     6,
}

// startHandoffTurn asks the loop, as this session's last turn, to write the
// handoff note its successor starts from. The inbox stays put; it is
// delivered to the fresh session after rotation.
func (actor *Actor) startHandoffTurn() {
	actor.handoffTurn = true
	actor.handoffReason = actor.rotateAsked
	if actor.handoffReason == "" {
		actor.handoffReason = store.RotationReasonFill
	}
	// Recorded before the turn runs, not after it: from this moment the
	// session has been told it ends here, and a restart in the window that
	// follows — mid-turn, or mid-drain after it — must retire the session
	// rather than resume one its own last turn retired (#66).
	actor.setRotationState(true, actor.handoffNote)
	actor.sendBatch([]Envelope{RotationEnvelope(time.Now(), actor.handoffReason)})
}

// sendBatch runs one turn over the given envelopes.
func (actor *Actor) sendBatch(batch []Envelope) {
	// currentBatch is the work, and only the work: it is what a lost turn is
	// redelivered from, and the notes below are re-prepended then from the
	// fields that still hold them.
	actor.currentBatch = batch
	if !actor.handoffTurn {
		// Ahead of the wake's own envelopes: a loop should know what it
		// failed to say before it decides what to say next (#154), then what
		// came of what it did say and asked for, and last how its own ask
		// for a wake was taken, so it can ask again at the end of this turn.
		// Never on a handoff turn: that session is ending, and news it
		// cannot act on would be spent on it; the fields keep it for the
		// successor.
		var notes []Envelope
		for _, note := range []*Envelope{actor.sendFailure, actor.reactionNote, actor.pollNote, actor.egressNote(), actor.wakeNote} {
			if note != nil {
				notes = append(notes, *note)
			}
		}
		actor.wakeNoteCarried = actor.wakeNoteCarried || actor.wakeNote != nil
		batch = append(notes, batch...)
	}

	texts := make([]string, 0, len(batch))
	trigger := store.TriggerTick
	answering := false
	for _, env := range batch {
		if env.Trigger != store.TriggerTick {
			trigger = env.Trigger
		}
		answering = answering || env.FromLoop
		if env.wakeOnly() {
			// it woke the loop for news the notes above tell
			continue
		}
		texts = append(texts, env.Text)
	}
	text := strings.Join(texts, "\n\n---\n\n")
	if actor.redelivered {
		// The lost attempts' sends are facts (immediate delivery, ADR-0026);
		// the retry must know what they were before its budget reopens
		// below. They accumulate in lostSends because each attempt's log
		// restarts empty — the last attempt's alone would forget what the
		// attempts before it sent.
		actor.redelivered = false
		if actor.deps.SendsThisTurn != nil {
			actor.lostSends = append(actor.lostSends, actor.deps.SendsThisTurn(actor.loop.ID)...)
		}
		if len(actor.lostSends) > 0 {
			var note strings.Builder
			note.WriteString("[system note · a previous attempt at this turn already sent the following; do not send them again]")
			for _, lost := range actor.lostSends {
				note.WriteString("\n- " + lost)
			}
			text = note.String() + "\n\n---\n\n" + text
		}
	}
	actor.turnAnswering = answering
	if actor.deps.OnTurnStart != nil {
		actor.deps.OnTurnStart(&actor.loop, answering)
	}
	if !actor.handoffTurn {
		if note := actor.takeEndedNote(); note != "" {
			// what the loop left running that will not wake it now (#1709)
			text = note + "\n\n---\n\n" + text
		}
	}
	if actor.promptDelta != "" && !actor.handoffTurn {
		// Ahead of everything else: the loop must read what now binds it
		// before it reads the work it binds, and before news about work it
		// already did. Withheld from a handoff turn for the same reason —
		// the successor session is spawned with the new prompt anyway.
		text = actor.promptDelta + "\n\n---\n\n" + text
	}
	if actor.freshSpawn {
		switch {
		case actor.handoffNote != "":
			// The note is not cleared here: a send that fails or a process
			// that dies before this turn completes must not cost it. It is
			// cleared when a turn finishes, by which point the fresh session
			// has the preamble in its history.
			text = RotationPreamble(&actor.loop, actor.handoffReason, actor.handoffNote, actor.recentReplies()) + "\n\n---\n\n" + text
		case actor.loopHadHistory():
			text = SessionLostPreamble(&actor.loop, actor.recentReplies()) + "\n\n---\n\n" + text
		}
	}

	turn := &store.Turn{
		ID:        newUUID(),
		LoopID:    actor.loop.ID,
		SessionID: actor.loop.CurrentSessionID,
		Trigger:   trigger,
		StartedAt: now(),
	}
	if err := actor.deps.Store.Turns().Create(context.Background(), turn); err != nil {
		actor.log().Error("turn create", "err", err)
	}
	actor.turn = turn
	actor.lastCall = claude.Usage{}
	actor.watchTurn(turn)
	actor.turnStartedAt.Store(turn.StartedAt)
	actor.clearMissedWake()
	actor.turnRefusal = ""
	actor.turnLimited, actor.turnLimitResets = false, 0

	for _, env := range batch {
		if payload, err := json.Marshal(env); err == nil {
			actor.storeEventFull("envelope", env.Trigger, string(payload))
		}
	}
	if notes := actor.putFiles(batch); notes != "" {
		text = notes + "\n\n---\n\n" + text
	}

	actor.turnTaken = false
	if err := sendTagged(actor.proc, turn.ID, text); err != nil {
		actor.log().Error("send failed", "err", err)
		actor.killProc(fmt.Sprintf("the hub could not hand the turn to claude: %v", err))
		// exit path will requeue currentBatch if the session was lost
		return
	}
	actor.idleTimer.Stop()
	actor.state = StateBusy
	actor.publishState()
}

func (actor *Actor) handleEvent(ev claude.Event) {
	switch {
	case ev.Type == "system" && ev.Subtype == "init":
		if ev.Init != nil && ev.Init.SessionID != "" && ev.Init.SessionID != actor.loop.CurrentSessionID {
			// authoritative id from the CLI (shouldn't differ, but trust it)
			actor.loop.CurrentSessionID = ev.Init.SessionID
			_ = actor.deps.Store.Loops().SetRuntime(context.Background(), actor.loop.ID, ev.Init.SessionID, actor.proc.PID())
		}
		actor.sawInit = true
		actor.deadResumes = 0
		if ev.Init != nil && ev.Init.Model != "" {
			// what the loop is really running on: its configured model may
			// be empty or an alias that floats between releases
			actor.activeModel = ev.Init.Model
			if ContextLimit(actor.activeModel) == 0 {
				// otherwise rotation stays off in total silence, and the loop
				// rides to the CLI's end-of-window compaction unnoticed
				actor.log().Warn("context window unknown; rotation will not trigger", "model", actor.activeModel)
			}
			if actor.deps.ObserveModel != nil {
				actor.deps.ObserveModel(&actor.loop, actor.spawnModel, actor.activeModel)
			}
		}
		actor.storeClaudeEvent(ev)
		if ev.Init != nil {
			actor.recordMCPReach(ev.Init)
			if status := ev.Init.HubMCPFailure(actor.hubMCPServer()); status != "" {
				actor.holdWithoutHub(status)
				return
			}
			if actor.hubUnreachable {
				actor.hubUnreachable = false
				actor.log().Info("hub MCP server connected again")
				actor.setWorkstationUp()
			}
		}
		if actor.state == StateWaking && actor.turn == nil {
			// spawned with no work (shouldn't normally happen)
			actor.state = StateIdle
			actor.holdFrom = time.Now()
			actor.armIdleTimer()
			actor.publishState()
		}
	case ev.BackgroundTasks != nil:
		actor.storeClaudeEvent(ev)
		actor.backgroundChanged(*ev.BackgroundTasks)
	case ev.Type == "system" && ev.Subtype == "task_notification":
		// a command the loop left running exited: the CLI takes it into a
		// turn of its own, or into the turn in flight (#1709)
		actor.notified = true
		actor.openBackgroundTurn()
		actor.storeClaudeEvent(ev)
	case ev.ReplayUUID != "":
		// the CLI took the hub's message into the turn it starts now; not
		// stored, since the envelope it carried already is
		actor.replays = true
		if actor.turn != nil && ev.ReplayUUID == actor.turn.ID {
			actor.turnTaken = true
		}
	case ev.Type == "assistant":
		// a turn nobody asked for is one the CLI started itself
		actor.openBackgroundTurn()
		// the API answered, so the CLI may have written the session
		actor.unwritten = ""
		// each API call of the turn reports its own usage here; the latest
		// one is the context-occupancy measure (the result's is summed)
		if ev.Assistant != nil && ev.Assistant.Usage != (claude.Usage{}) {
			actor.lastCall = ev.Assistant.Usage
		}
		if claude.IsLoginRejected(ev.Assistant) {
			actor.turnRefusal = ev.Assistant.Text
		}
		if claude.IsUsageLimited(ev.Assistant) {
			actor.turnLimited = true
		}
		actor.storeClaudeEvent(ev)
	case ev.Type == "rate_limit_event":
		actor.storeClaudeEvent(ev)
		if resets, ok := claude.UsageLimitResets(ev.RateLimit); ok {
			actor.turnLimited, actor.turnLimitResets = true, resets
		}
		if observed, ok := planUsageFrom(ev.RateLimit, now()); ok && actor.deps.PlanUsage != nil {
			if err := actor.deps.PlanUsage.Observe(context.Background(), actor.login(), observed); err != nil {
				actor.log().Error("plan usage", "err", err)
			} else if actor.deps.PlanCap != nil {
				// judged before the turn ends, so its end is the boundary
				// a cap this report crossed takes hold at
				if err := actor.deps.PlanCap.Refresh(context.Background()); err != nil {
					actor.log().Error("plan cap", "err", err)
				}
			}
		}
	case ev.Type == "stream_event":
		// live deltas: publish only, never persist
		actor.deps.Bus.Publish(bus.Item{Kind: bus.KindAgentEvent, LoopID: actor.loop.ID, Payload: json.RawMessage(ev.Raw)})
	case ev.Type == "result":
		actor.storeClaudeEvent(ev)
		if actor.hubUnreachable && actor.state == StateDraining && actor.turn == nil {
			// a turn that outran the kill holdWithoutHub sent: its batch
			// is back in the queue, and it ran without the hub's tools
			return
		}
		if actor.replays && actor.turn != nil && actor.notified && !actor.turnTaken && actor.turn.Trigger != store.TriggerBackground {
			// The CLI ran a turn of its own for a command that exited
			// before it took the hub's message: that turn is this result,
			// and the hub's is still to come (#1709).
			actor.notified = false
			actor.finishBackgroundTurn(ev.Result)
			return
		}
		// Only a turn of the CLI's own takes a notification. One heard
		// during the hub's turn waits for its own, which may run before
		// the hub's next message does. A notification the hub's turn
		// took with its message stays set, which is harmless: once the
		// CLI replays, a result before the replay is never the hub's.
		if actor.turn != nil && actor.turn.Trigger == store.TriggerBackground {
			actor.notified = false
		}
		actor.turnTaken = false
		actor.finishTurn(ev)
	default:
		actor.storeClaudeEvent(ev)
	}
}

func (actor *Actor) finishTurn(ev claude.Event) {
	res := ev.Result
	// a result with no turn is one nobody accounted for, so it does not
	// restart the hold either (#1709)
	hubsTurn := actor.turn != nil && actor.turn.Trigger != store.TriggerBackground
	loginRejected := actor.turnRefusal != "" && res != nil && res.IsError && !actor.handoffTurn
	// a turn the plan's usage limit refused is held like a capped one
	limitRefused := !loginRejected && actor.turnLimited && res != nil && res.IsError && !actor.handoffTurn
	if !loginRejected {
		// a refused login is not a turn that ran: the ladder keeps climbing
		actor.backoff = 0
	}
	actor.freshSpawn = false
	actor.unwritten = ""
	if claude.IsPromptTooLong(res) {
		actor.recordOversizedBatch()
	}
	if actor.turn != nil && res != nil {
		actor.recordTurnEnd(actor.turn, res, loginRejected, limitRefused)
	}
	if loginRejected {
		actor.rejectLogin(actor.turnRefusal)
		return
	}
	if limitRefused {
		if hubsTurn {
			actor.notesTold()
		}
		actor.holdForUsageLimit(actor.turnLimitResets)
		return
	}
	if res != nil && !res.IsError && !actor.handoffTurn {
		actor.usageLimitPassed()
	}
	if actor.loginRejected && !actor.handoffTurn {
		actor.loginRejected = false
		actor.log().Info("claude login accepted again")
		actor.publishLoginNotice(surface.LoginNotice{HostLogin: !actor.runsOnHubToken()})
		actor.setWorkstationUp()
	}
	if claude.IsUnrecognizedModel(res) && !actor.handoffTurn {
		if actor.spawnModel == actor.loop.Model {
			actor.refuseModel(res.ResultText)
		} else {
			actor.retryEditedModel()
		}
		return
	}
	actor.turn = nil
	actor.unwatchTurn()
	actor.currentBatch = nil
	actor.lostSends = nil
	if actor.handoffTurn {
		// A handoff turn carries neither note — sendBatch withholds both —
		// so neither is spent here: both stay owed to the next session.
		// finishHandoff replaces the handoff note with the one this turn
		// wrote, and keeps the reason it was asked for.
		actor.finishHandoff(res)
		return
	}
	if hubsTurn {
		actor.notesTold()
	}
	actor.measureContext()

	// A capped loop starts no turn here, the handoff included, which
	// spends the plan like any other: this is the quiet boundary the cap
	// takes hold at (ADR-0047). So is it for a cloud loop its public
	// address holds (ADR-0056).
	held := actor.held()
	// A rotation the fill arms waits while background commands run, since
	// the fresh process would end them; one the operator asks for does not
	// (#1709).
	rotationDue := (actor.armed && actor.background == 0 || actor.rotateAsked != "") && !actor.paused && !held && !actor.hasWork()
	if actor.envStale && !rotationDue {
		// the env changed during the turn: the queued work, if any, waits
		// for the process its next turn spawns with the new env (#640). A
		// rotation due here goes ahead instead: it spawns a fresh process
		// anyway, and that wake reads the new env.
		actor.closeIdleProcess()
		return
	}
	if !actor.paused && !held && actor.hasWork() {
		actor.startTurn()
		return
	}
	if rotationDue {
		// quiet boundary: the wake left no queued work, so this is the
		// cheapest moment to shed the context (ADR-0022) — whether the
		// fill armed it or the operator asked for it
		actor.startHandoffTurn()
		return
	}
	actor.state = StateIdle
	if hubsTurn || actor.holdFrom.IsZero() {
		// only a turn the hub started restarts the hold (#1709)
		actor.holdFrom = time.Now()
	}
	if actor.background > 0 && !actor.mayHoldCommands() {
		// a command's exit would start a turn the loop may not take
		actor.endHeldCommands(actor.stopHoldingWhy())
		return
	}
	actor.armIdleTimer()
	actor.publishState()
}

// finishHandoff ends the rotation's handoff turn: the reply is the note the
// next session starts from (an errored turn donates none — the rotation still
// happens with the summary-less carry), and the process is drained so the
// rotation lands on a dead process rather than under a live one.
func (actor *Actor) finishHandoff(res *claude.ResultInfo) {
	actor.handoffTurn = false
	actor.handoffNote = ""
	if res != nil && !res.IsError {
		actor.handoffNote = strings.TrimSpace(res.ResultText)
	}
	actor.rotateOnExit = true
	actor.setRotationState(true, actor.handoffNote)
	actor.state = StateDraining
	actor.publishState()
	_ = actor.proc.CloseStdin()
	// the timer becomes the drain's deadline: a process that ignores EOF
	// would otherwise park the rotation — and any queued work — forever
	actor.idleTimer.Reset(drainGrace)
}

// setRotationState mirrors the actor's rotation bookkeeping into the store so
// a restart inherits the decision instead of the loop paying for it twice
// (#66). Best effort, like the other runtime writes: a failed write costs the
// old behaviour, never the rotation.
func (actor *Actor) setRotationState(pending bool, note string) {
	actor.loop.RotatePending = pending
	actor.loop.RotateReason = actor.handoffReason
	actor.loop.HandoffNote = note
	if err := actor.deps.Store.Loops().SetRotation(context.Background(), actor.loop.ID, pending, actor.handoffReason, note); err != nil {
		actor.log().Error("persist rotation state", "err", err)
	}
}

// contextOccupancy is what a session's next prompt would carry into the
// window after this API call: the prompt it sent, the cached prefix it
// reread, and the suffix it just wrote to the cache (the next call rereads
// that too). The same formula backs the CLI's own /context gauge.
func contextOccupancy(usage claude.Usage) int {
	return usage.InputTokens + usage.CacheReadTokens + usage.CacheCreationTokens
}

// measureContext records how full the model's window was when the turn that
// just finished made its last API call, and arms rotation once it crosses
// the arm threshold. The last call, not the result event's usage: the CLI
// sums usage across the turn's API steps, and every step rereads the cached
// prefix, so a long turn's sum reaches multiples of the window (#94). An
// unknown window never arms: a ratio against a guess would rotate on
// fiction. Zero usage (an errored turn) keeps the previous measurement
// rather than reading as empty.
func (actor *Actor) measureContext() {
	window := ContextLimit(actor.activeModel)
	tokens := contextOccupancy(actor.lastCall)
	if window <= 0 || tokens == 0 {
		return
	}
	actor.fillPct = FillPercent(tokens, window)
	// Recomputed, not latched: a drop below the threshold — the CLI compacted
	// after all, or the operator raised the bar — disarms a pointless rotation.
	actor.armed = actor.fillPct >= actor.armPct
}

func (actor *Actor) armIdleTimer() {
	if actor.background > 0 {
		// held open while its background commands run, for the hold
		// counted from the end of the last turn the hub started (#1709)
		actor.idleTimer.Reset(max(0, time.Until(actor.holdFrom.Add(actor.backgroundHold()))))
		return
	}
	timeout := time.Duration(actor.loop.IdleTimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 90 * time.Second
	}
	actor.idleTimer.Reset(timeout)
}

func (actor *Actor) handleIdleTimeout() {
	if actor.proc == nil {
		return
	}
	switch actor.state {
	case StateIdle:
		if actor.background > 0 {
			actor.endingBy = store.BackgroundEndedHold
		}
		actor.closeIdleProcess()
	case StateDraining:
		// the process ignored EOF past the grace: kill it — the exit path
		// still carries out whatever the drain was for (sleep or rotation)
		actor.log().Warn("drain timed out; killing process")
		actor.killProc("claude did not finish within the drain's grace, so the hub ended it")
	}
}

// closeIdleProcess drains a process that is between turns. Its exit puts
// the loop to sleep, and wakes it again at once if work is queued.
func (actor *Actor) closeIdleProcess() {
	actor.envStale = false
	actor.state = StateDraining
	actor.publishState()
	_ = actor.proc.CloseStdin()
	// exit arrives via procEvents close; the timer re-arms as the drain's
	// deadline
	actor.idleTimer.Reset(drainGrace)
}

// refreshEnv is RefreshEnv on the actor's goroutine.
func (actor *Actor) refreshEnv() {
	switch {
	case actor.proc == nil || actor.state == StateDraining:
		// the next spawn reads the env
	case actor.state == StateIdle:
		actor.closeIdleProcess()
	default:
		actor.envStale = true
	}
}

func (actor *Actor) handleProcExit() {
	exit := actor.awaitExit()
	pid := actor.proc.PID()
	actor.proc = nil
	actor.procEvents = nil
	actor.idleTimer.Stop()
	_ = actor.deps.Store.Loops().SetRuntime(context.Background(), actor.loop.ID, actor.loop.CurrentSessionID, 0)
	actor.storeHubEvent("proc_exit", fmt.Sprintf(`{"pid":%d,"code":%d}`, pid, exit.Code))
	actor.leavePlainContainer()

	wasDraining := actor.state == StateDraining
	inTurn := actor.turn != nil
	wasHandoff := actor.handoffTurn
	actor.handoffTurn = false
	killedFor := actor.killedFor
	actor.killedFor = ""
	actor.commandsEnded(killedFor)
	sessionLost := claude.IsSessionNotFound(exit)
	// A resume that dies before the CLI announces itself never loaded the
	// session at all. One can be a blip; a run of them means this session
	// cannot be resumed any more, whatever the CLI printed about it — which
	// is why this is classified by what the process did rather than by
	// matching a message. A process the operator ended (a kill, a pause or
	// a power verb) failed at nothing, before its init or after, so it is
	// never one (#1302).
	operatorEnded := killedFor == killedByOperator || strings.HasPrefix(killedFor, endedByVerb)
	deadOnResume := !actor.freshSpawn && !actor.sawInit && exit.Code != 0 && !operatorEnded
	if deadOnResume {
		actor.deadResumes++
	}

	if inTurn {
		// process died mid-turn
		turn := actor.turn
		turn.EndedAt = now()
		turn.IsError = true
		if turn.ResultText == "" {
			turn.ResultText = killedFor
		}
		if turn.ResultText == "" {
			turn.ResultText = exitReason(exit, sessionLost)
		}
		_ = actor.deps.Store.Turns().Finish(context.Background(), turn)
		actor.turn = nil
		actor.unwatchTurn()
		// a turn the operator ended is no evidence either way: it neither
		// counts toward turn_errors nor clears it (#1420)
		if !operatorEnded {
			actor.noteTurnEnd(true, turn.EndedAt)
		}
		actor.watchSends()
	}

	switch {
	case wasHandoff:
		// the handoff turn died with the process; rotate anyway — the crash
		// costs the note, not the rotation. Its envelope is not requeued: the
		// rotation it asked for is happening.
		actor.currentBatch = nil
		actor.rotateContext(claude.LastLines(exit.Stderr, 500))
	case wasDraining || (exit.Code == 0 && !inTurn):
		// clean idle exit
		actor.currentBatch = nil
		if actor.rotateOnExit {
			actor.rotateContext("")
			return
		}
		if actor.loginRejected || actor.hubUnreachable {
			// the work waits on the ladder, not on the next spawn: an
			// immediate wake would only be refused again
			actor.crashBackoff()
			return
		}
		actor.state = StateAsleep
		actor.publishState()
		if len(actor.inbox) > 0 && !actor.paused && !actor.loop.WorkstationOff && !actor.held() && !actor.powering {
			actor.wake() // message raced the idle close
		}
	case sessionLost:
		// the CLI said outright that the session is gone
		actor.noteWakeFailure(WakeFailureCrashed)
		// the runtime may say why after the CLI's words, as the cloud one
		// does for a session it won't carry on (#1278)
		actor.rotateSession("session_lost", claude.LastLines(exit.Stderr, 500))
	case deadOnResume:
		// The session never loaded. One failure gets an ordinary retry — it
		// may have been a blip — but a session that cannot be resumed twice
		// running will not be resumable later either. Retrying it forever
		// would leave a perfectly healthy loop reading as dead, so rotate
		// onto a fresh session and carry the mission across.
		actor.storeHubEvent("resume_failed",
			fmt.Sprintf(`{"session":%q,"attempt":%d,"stderr":%q}`,
				actor.loop.CurrentSessionID, actor.deadResumes, claude.LastLines(exit.Stderr, 500)))
		actor.noteWakeFailure(WakeFailureCrashed)
		if actor.deadResumes >= deadResumeLimit {
			actor.rotateSession("session_unusable", claude.LastLines(exit.Stderr, 500))
			return
		}
		// keep the undelivered work: the retry is what earns the second
		// data point
		actor.requeueBatch()
		actor.crashBackoff()
	default:
		actor.storeHubEvent("crash", fmt.Sprintf(`{"code":%d,"stderr":%q}`, exit.Code, claude.LastLines(exit.Stderr, 2000)))
		actor.log().Warn("claude process crashed", "code", exit.Code, "stderr", claude.LastLines(exit.Stderr, 500))
		actor.carryCrashedBatch(killedFor)
		if operatorEnded {
			// The operator ended it: nothing failed, so nothing backs off
			// either. The ladder doesn't climb, and work that waits wakes
			// the loop as soon as the verb lets it, as after a clean exit
			// (#1302). A pause leaves it paused; its resume wakes it.
			actor.noteWakeFailure("")
			actor.state = StateAsleep
			actor.publishState()
			if len(actor.inbox) > 0 && !actor.paused && !actor.loop.WorkstationOff && !actor.held() && !actor.powering {
				actor.wake()
			}
			return
		}
		actor.noteWakeFailure(WakeFailureCrashed)
		actor.crashBackoff()
	}
}

// notesTold spends the notes the turn just ended carried: they are in the
// session's history now. A completed turn calls it, and so does one the
// usage limit refused, whose prompt the CLI wrote to the session before
// the API refused it (#1977). A turn the CLI started itself carried none,
// whatever was collected before it, so it spends none. Any other turn that
// did not complete owes them again rather than losing them (#154, ADR-0040,
// ADR-0041).
func (actor *Actor) notesTold() {
	// any pending handoff note reached its session, and the reason told
	// with it is spent too
	if actor.handoffNote != "" || actor.handoffReason != "" {
		actor.handoffNote, actor.handoffReason = "", ""
		actor.setRotationState(actor.loop.RotatePending, "")
	}
	actor.endedNoteTold()
	if len(actor.sendFailureIDs) > 0 {
		if err := actor.deps.Store.Messages().MarkSendFailuresTold(
			context.Background(), actor.sendFailureIDs, now()); err != nil {
			actor.log().Error("mark send failures told", "err", err)
		}
		actor.sendFailure, actor.sendFailureIDs = nil, nil
	}
	if len(actor.reactionIDs) > 0 {
		if err := actor.deps.Store.Reactions().MarkTold(context.Background(), actor.reactionIDs, now()); err != nil {
			actor.log().Error("mark reactions told", "err", err)
		}
		actor.reactionNote, actor.reactionIDs = nil, nil
	}
	if actor.pollNote != nil {
		if err := actor.deps.Store.Polls().MarkVotesTold(context.Background(), actor.pollVoteIDs, now()); err != nil {
			actor.log().Error("mark votes told", "err", err)
		}
		if err := actor.deps.Store.Polls().MarkClosesTold(context.Background(), actor.pollCloseIDs, now()); err != nil {
			actor.log().Error("mark poll closes told", "err", err)
		}
		actor.pollNote, actor.pollVoteIDs, actor.pollCloseIDs = nil, nil, nil
	}
	if len(actor.egressOutcomes) > 0 {
		if err := actor.deps.Store.EgressRequests().MarkTold(context.Background(), actor.loop.ID, actor.egressOutcomes, now()); err != nil {
			actor.log().Error("mark egress outcomes told", "err", err)
		}
		actor.egressOutcomes = nil
	}
	if actor.promptDelta != "" {
		// the hash the note earned becomes the one later wakes compare
		// against: a second change is a second note, the same change is not
		actor.promptDelta = ""
		actor.setPromptHash(context.Background(), actor.promptHash)
	}
}

// carryCrashedBatch settles the batch of a turn whose process died (#1189,
// ADR-0026). A process killed from outside (a workstation's daemon going
// away, the OOM killer) or ended by a power verb leaves a turn nobody
// answered, and a person's message must not vanish with the process it was
// handed to: the batch goes back to the front of the queue for the retry,
// as a lost session's does, and a switched-off workstation holds it until it
// is on again. The operator's kill ends a turn on purpose, and a batch of
// ticks only needs no repeat, since the next tick comes on its own: neither
// is said again. A power verb's end is the operator's too, so it costs the
// batch no attempt. Every other death counts against each envelope it
// carried, and an envelope whose turn has died that way crashAttemptLimit
// times is dropped, with an event saying so, rather than held at the front
// of the queue where nothing behind it could ever be answered. A message
// that joined the batch later keeps its own count and goes back.
func (actor *Actor) carryCrashedBatch(killedFor string) {
	batch := actor.currentBatch
	switch {
	case len(batch) == 0:
		return
	case killedFor == killedByOperator || !carriesMessage(batch):
		// the lost-send tally belongs to the batch, and dies with it
		actor.currentBatch = nil
		actor.lostSends = nil
		return
	case strings.HasPrefix(killedFor, endedByVerb):
		actor.requeueBatch()
		return
	}
	var kept, dropped []Envelope
	for _, env := range batch {
		env.crashes++
		if env.crashes < crashAttemptLimit {
			kept = append(kept, env)
		} else {
			dropped = append(dropped, env)
		}
	}
	if len(dropped) > 0 {
		// marked before anything says the batch was dropped, so whatever
		// rereads the message on it reads the mark
		actor.tellDropped(dropped)
		actor.storeHubEvent("batch_dropped", fmt.Sprintf(`{"envelopes":%d,"attempts":%d}`,
			len(dropped), crashAttemptLimit))
		actor.log().Warn("dropped what crashed every process that ran it",
			"envelopes", len(dropped), "attempts", crashAttemptLimit)
	}
	actor.currentBatch = kept
	if len(kept) == 0 {
		actor.lostSends = nil
	}
	actor.requeueBatch()
}

// tellDropped records each dropped message as dropped by this loop, and
// publishes it, so the control room rereads it and the surfaces tell a
// person who sent one that it was not taken, rather than leave them
// believing the loop heard them (#1205).
func (actor *Actor) tellDropped(dropped []Envelope) {
	ctx := context.Background()
	for _, env := range dropped {
		id, ok := ParseMessageRef(env.Ref)
		if !ok {
			continue
		}
		if err := actor.deps.Store.Messages().MarkDropped(ctx, id, actor.loop.ID); err != nil {
			actor.log().Error("record dropped message", "message", id, "err", err)
		}
		message, err := actor.deps.Store.Messages().Get(ctx, id)
		if err != nil {
			actor.log().Error("read dropped message", "message", id, "err", err)
			continue
		}
		actor.deps.Bus.Publish(bus.Item{Kind: bus.KindMessageDropped, LoopID: actor.loop.ID, Payload: &surface.DropNotice{
			LoopID: actor.loop.ID, LoopName: actor.loop.Name, MessageID: id,
			FromLoop: message.Origin == store.OriginLoop, Conversation: message.Conversation, DMPerson: message.DMPerson,
		}})
	}
}

// carriesMessage reports whether a batch holds anything but ticks.
func carriesMessage(batch []Envelope) bool {
	for _, env := range batch {
		if env.Trigger != store.TriggerTick {
			return true
		}
	}
	return false
}

// requeueBatch puts the turn's unanswered batch back at the front of the
// inbox, marked as a repeat so its next attempt learns what this one sent.
func (actor *Actor) requeueBatch() {
	if len(actor.currentBatch) == 0 {
		return
	}
	actor.inbox = append(actor.currentBatch, actor.inbox...)
	actor.currentBatch = nil
	actor.redelivered = true
}

// refuseModel stops the loop on a model the API does not know (#289). Every
// turn would fail the same way, free and fast, so retrying is a loop that
// looks alive and does nothing. What the refused turn carried, and whatever
// queued behind it, is stored to be said again once the model is fixed, as
// for a paused loop; ticks are dropped, since the fix brings its own.
func (actor *Actor) refuseModel(sentence string) {
	ctx := context.Background()
	for _, env := range append(actor.currentBatch, actor.inbox...) {
		if env.Trigger == store.TriggerTick {
			continue
		}
		if raw, err := json.Marshal(env); err == nil {
			_ = actor.deps.Store.Inbox().Push(ctx, actor.loop.ID, string(raw), now())
		}
	}
	actor.inbox = nil

	actor.loop.ModelRefusal = sentence
	if err := actor.deps.Store.Loops().SetModelRefusal(ctx, actor.loop.ID, actor.spawnModel, sentence, now()); err != nil {
		actor.log().Error("record model refusal", "err", err)
	}
	actor.storeHubEvent("model_unrecognized",
		fmt.Sprintf(`{"model":%q,"detail":%q}`, actor.spawnModel, sentence))
	actor.log().Warn("model not recognized; loop holds until it is edited", "model", actor.spawnModel)
	actor.drainRefusedProcess()
}

// rejectLogin holds the loop on a login the API refused (#405). Every turn
// would fail the same way, free and fast, until the operator logs in again,
// and that happens outside Rulo, so nothing here can wait for it: the loop
// raises the unauthenticated alert and climbs the crash ladder, each rung a
// free probe of whether the login is back. The refused batch never reached
// the model, so it goes back to the front of the queue, and the notes the
// turn owed stay owed. Its ticks do not pile up behind it: the queue keeps
// one, the latest, until a turn authenticates (#420).
func (actor *Actor) rejectLogin(sentence string) {
	hostLogin := !actor.runsOnHubToken()
	fix := "log in again with claude on the host"
	if !hostLogin {
		fix = "sign in with Claude again in Settings"
	}
	if !actor.loginRejected {
		// the first refusal of this outage; the retries that follow it are
		// refused the same way and have nothing new to tell the owner
		actor.publishLoginNotice(surface.LoginNotice{Refused: true, Sentence: sentence, HostLogin: hostLogin})
	}
	actor.loginRejected = true
	actor.setWorkstationDown(DownReasonUnauthenticated, fmt.Sprintf("The Claude login was rejected (%s); %s", sentence, fix))
	actor.inbox = latestTickOnly(append(append([]Envelope(nil), actor.currentBatch...), actor.inbox...))
	actor.drainRefusedProcess()
}

// holdWithoutHub holds the loop on a claude whose Rulo MCP server did not
// connect (#476). Its turns would run without the hub's tools, so nothing
// the loop said would reach anyone, and the fleet would show it healthy.
// The CLI reports this at init, before the turn's first API call, so the
// process is killed there and the batch goes back to the front of the
// queue, untouched by the model. The fault is outside the loop (a listener
// the workstation cannot reach, a token the hub refuses), so the loop finds
// it fixed by retrying on the crash ladder, holding one tick as a refused
// login does. A handoff turn is let run: its note needs no tools, and the
// rotation it is for still happens.
func (actor *Actor) holdWithoutHub(status string) {
	actor.hubUnreachable = true
	why := fmt.Sprintf(
		"claude reported its Rulo MCP server %s, so the loop cannot send anything: the workstation cannot reach the hub's loop listener, or the hub refused its token", status)
	actor.setWorkstationDown(DownReasonHubUnreachable, why)
	if actor.handoffTurn {
		return
	}
	if actor.turn != nil {
		actor.turn.EndedAt = now()
		actor.turn.IsError = true
		actor.turn.ResultText = why
		_ = actor.deps.Store.Turns().Finish(context.Background(), actor.turn)
	}
	if actor.freshSpawn {
		// The kill comes before the turn's first API call, and the CLI
		// writes a session only after it: a resume of the session this
		// process began would fail as unknown, and rotate the loop for a
		// loss that never happened. The next wake begins another (#1163).
		_ = actor.deps.Store.Sessions().End(context.Background(), actor.loop.CurrentSessionID, store.EndReasonCrash, now())
		actor.loop.CurrentSessionID = ""
		_ = actor.deps.Store.Loops().SetRuntime(context.Background(), actor.loop.ID, "", 0)
	}
	actor.inbox = latestTickOnly(append(append([]Envelope(nil), actor.currentBatch...), actor.inbox...))
	actor.turn = nil
	actor.unwatchTurn()
	actor.currentBatch = nil
	actor.state = StateDraining
	actor.publishState()
	if actor.proc != nil {
		_ = actor.proc.Kill()
	}
}

// latestTickOnly leaves one tick in envs: the latest, whose header tells
// the loop the time it wakes at, in the place of the first, so the queue's
// order is otherwise untouched. A tick with words wins over a later one
// without (SendFailedWake): the wordless one only wakes the loop, and the
// worded one's turn tells the same notes. Messages are kept as they are.
func latestTickOnly(envs []Envelope) []Envelope {
	first, last, lastWorded, ticks := -1, -1, -1, 0
	for i, env := range envs {
		if env.Trigger == store.TriggerTick {
			if first < 0 {
				first = i
			}
			last = i
			if !env.wakeOnly() {
				lastWorded = i
			}
			ticks++
		}
	}
	if ticks < 2 {
		return envs
	}
	if lastWorded >= 0 {
		last = lastWorded
	}
	kept := make([]Envelope, 0, len(envs))
	for i, env := range envs {
		switch {
		case i == first:
			kept = append(kept, envs[last])
		case env.Trigger != store.TriggerTick:
			kept = append(kept, env)
		}
	}
	return kept
}

// runsOnHubToken reports whether the loop's claude logs in with the hub's
// Claude token, through the Claude proxy (ADR-0058), rather than the host's
// own login.
func (actor *Actor) runsOnHubToken() bool {
	loopRuntime := actor.deps.runtimeFor(actor.loop.Runtime)
	return loopRuntime != nil && needsClaudeToken(loopRuntime)
}

// publishLoginNotice hands the surfaces a change in the loop's Claude login,
// for them to tell its owner (#419). The loop cannot tell them itself: a
// refused login leaves it no turn to speak with.
func (actor *Actor) publishLoginNotice(notice surface.LoginNotice) {
	notice.LoopID = actor.loop.ID
	notice.LoopName = actor.loop.Name
	actor.deps.Bus.Publish(bus.Item{Kind: bus.KindClaudeLogin, LoopID: actor.loop.ID, Payload: &notice})
}

// retryEditedModel handles a refusal of a model the operator replaced while
// the turn ran (#289). The refusal is about a model the loop no longer runs
// on, so nothing holds and nothing is recorded: the turn's batch, tick
// included, goes back to the front of the queue, and the process that ran
// the old model is drained so that the next one is spawned on the new.
func (actor *Actor) retryEditedModel() {
	actor.storeHubEvent("model_retry",
		fmt.Sprintf(`{"model":%q,"refused":%q}`, actor.loop.Model, actor.spawnModel))
	actor.inbox = append(append([]Envelope(nil), actor.currentBatch...), actor.inbox...)
	actor.drainRefusedProcess()
}

// drainRefusedProcess ends a refused turn and the process it ran in:
// nothing that process could do under its model is worth keeping it for.
// The notes the turn owed stay owed: it did not deliver them.
func (actor *Actor) drainRefusedProcess() {
	actor.turn = nil
	actor.unwatchTurn()
	actor.currentBatch = nil
	actor.lostSends = nil
	actor.state = StateDraining
	actor.publishState()
	if actor.proc != nil {
		_ = actor.proc.CloseStdin()
		actor.idleTimer.Reset(drainGrace)
	}
}

// recordOversizedBatch notes that the turn's payload did not fit the model's
// context window. The batch dies with the turn either way — what this adds is
// a verdict the operator can act on: an ordinary errored turn says a loop
// failed, while this says a specific message was too big to deliver and no
// retry will change that. The text is not recorded: it is the thing
// that was too large, and the timeline is not the place for it.
func (actor *Actor) recordOversizedBatch() {
	chars := 0
	for _, env := range actor.currentBatch {
		chars += len(env.Text)
	}
	actor.storeHubEvent("message_too_long", fmt.Sprintf(
		`{"messages":%d,"chars":%d,"model":%q,"window_tokens":%d}`,
		len(actor.currentBatch), chars, actor.activeModel, ContextLimit(actor.activeModel)))
	actor.log().Warn("message too long for the model's context window",
		"messages", len(actor.currentBatch), "chars", chars, "model", actor.activeModel)
}

// rotateSession abandons the loop's claude session and starts a fresh one,
// carrying the mission and the loop's recent replies across through the
// handoff preamble. Undelivered work is requeued, so nothing said to the loop
// is lost — only the model's own recollection of the conversation is.
func (actor *Actor) rotateSession(reason, detail string) {
	old := actor.loop.CurrentSessionID
	_ = actor.deps.Store.Sessions().End(context.Background(), old, store.EndReasonLost, now())
	if detail == "" {
		actor.storeHubEvent(reason, fmt.Sprintf(`{"old_session":%q}`, old))
	} else {
		actor.storeHubEvent(reason, fmt.Sprintf(`{"old_session":%q,"stderr":%q}`, old, detail))
		actor.log().Warn("session cannot be resumed; rotating", "old_session", old, "stderr", detail)
	}
	actor.requeueBatch()
	actor.retireSession()
	// The retry, not an immediate wake: a rotation forced by failure is no
	// evidence that a spawn will work now, and waking straight into one
	// respawns a permanently broken loop every few seconds (#89). The
	// ladder it climbs is the same one an ordinary crash climbs, so the
	// two interleave into one sequence instead of resetting each other.
	actor.crashBackoff()
}

// rotateContext is the deliberate counterpart of rotateSession (ADR-0022):
// the context crossed its threshold and the old session is retired by choice,
// its handoff note (when one was captured) waiting to seed the next session's
// first turn.
func (actor *Actor) rotateContext(detail string) {
	actor.rotateOnExit = false
	// A rotation taken by choice starts the new session unburdened: the old
	// one was working, it just filled up.
	actor.backoff = 0
	old := actor.loop.CurrentSessionID
	_ = actor.deps.Store.Sessions().End(context.Background(), old, store.EndReasonRotated, now())
	if detail == "" {
		actor.storeHubEvent("context_rotated", fmt.Sprintf(`{"old_session":%q,"fill_pct":%d}`, old, actor.fillPct))
	} else {
		actor.storeHubEvent("context_rotated", fmt.Sprintf(`{"old_session":%q,"fill_pct":%d,"stderr":%q}`, old, actor.fillPct, detail))
	}
	actor.log().Info("context rotated", "old_session", old, "fill_pct", actor.fillPct)
	actor.startFreshSession()
}

// retireSession forgets the current session without deciding what happens
// next; the callers differ on that. The cleared id is persisted immediately:
// a loop that goes quiet after rotating may not wake again before a server
// restart, and a restart must not resurrect the retired session.
//
// The retry ladder is deliberately left alone here. A rotation the loop was
// driven to by failure is no evidence that anything works, and clearing the
// backoff on that path let a loop that could not spawn at all respawn every
// few seconds forever (#89). The paths that know better clear it: a turn
// that completed, and a rotation taken by choice.
func (actor *Actor) retireSession() {
	if actor.rotateAsked == store.RotationReasonRehome {
		// a rehome asked for but overtaken before its handoff turn ran: the
		// move is still owed, and this is the boundary it was waiting for
		actor.handoffReason = store.RotationReasonRehome
	}
	if actor.handoffReason == store.RotationReasonRehome {
		actor.loop.RotateReason = store.RotationReasonRehome
		actor.moveIntoWorkstation()
	}
	actor.loop.CurrentSessionID = ""
	actor.rotated = false
	_ = actor.deps.Store.Loops().SetRuntime(context.Background(), actor.loop.ID, "", 0)
	actor.deadResumes = 0
	actor.armed = false
	actor.rotateAsked = ""
	// The successor session is created with the current prompt, so it is
	// owed no note; the one the old session had not yet been given dies
	// with it.
	actor.promptDelta = ""
	// The pending rotation is spent with the session it was pending on,
	// whichever path retired it — a rotation by choice, or a failure that
	// overtook one. Left set, it is a latch: the next restart would read it
	// against a healthy session, retire that one as rotated, and re-apply a
	// note it has already carried. The note itself is not cleared here — it
	// is owed to the next session's first turn, restart or no.
	actor.setRotationState(false, actor.handoffNote)
	actor.fillPct = 0
	actor.state = StateAsleep
	actor.publishState()
}

// startFreshSession retires the session and wakes straight onto a new one:
// the path for a loop that is working — a finished turn, or a rotation taken
// by choice.
func (actor *Actor) startFreshSession() {
	actor.retireSession()
	// set after retireSession, which spends it on every other path
	actor.rotated = true
	// Never wake while a power verb is underway: stopProcess can land here
	// mid-verb via a draining rotation, and a process spawned now would run
	// on the workstation the verb is about to halt or destroy. The queued
	// work stays put; the verb's end delivers it.
	if len(actor.inbox) > 0 && !actor.paused && !actor.loop.WorkstationOff && !actor.held() && !actor.powering {
		actor.wake()
	}
}

func (actor *Actor) crashBackoff() {
	if actor.backoff == 0 {
		actor.backoff = backoffStart
	} else {
		actor.backoff *= 2
		if actor.backoff > backoffCap {
			actor.backoff = backoffCap
		}
	}
	actor.state = StateAsleep
	actor.publishState()
	if len(actor.inbox) > 0 {
		// The wait is the only visible sign that a loop is failing rather
		// than idle, and the ladder it climbs is what says "this is not
		// getting better" — so record it where the operator reads the
		// loop's story, next to the crash it follows.
		actor.storeHubEvent("retry_scheduled", fmt.Sprintf(`{"in_ms":%d}`, actor.backoff.Milliseconds()))
		actor.retryTimer.Reset(actor.backoff)
	}
}

func (actor *Actor) handleShutdown() {
	if actor.proc != nil {
		_ = actor.proc.Kill()
		actor.proc.Wait()
		_ = actor.deps.Store.Loops().SetRuntime(context.Background(), actor.loop.ID, actor.loop.CurrentSessionID, 0)
	}
}

// --- workstation liveness (ADR-0017: a seam duty, surfaced as a state) ---

// noClaudeTokenDetail is the workstation-down reason shown when a contained
// loop's Claude login, login "" for the default, has no token to run claude
// under. It names only the sign-in, which #929 leaves as Settings' one way
// in; another login's names it, since the default may be signed in.
func noClaudeTokenDetail(login string) string {
	if login == "" {
		return "Claude login not signed in. Sign in with Claude in Settings"
	}
	return fmt.Sprintf("Claude login %s not signed in. Its owner or an admin signs it in", login)
}

// needsClaudeToken reports whether a runtime is a contained workstation that
// must carry the operator's setup-token. Bare loops use the host login, and
// a cloud session the account's sign-in: the setup-token never leaves the
// hub's machine for Anthropic's (ADR-0056).
func needsClaudeToken(loopRuntime runtime.Runtime) bool {
	return loopRuntime.Kind() == store.RuntimeDocker
}

// buildExecEnv assembles a wake's env: the system-injected vars first, then
// each attached env-var connection's variable overlaid on top (ADR-0043).
// They are applied last on purpose — an attached env-var wins a name
// collision with a system var, the operator's deliberate escape hatch (a
// per-loop CLAUDE_CODE_OAUTH_TOKEN, say). Other kinds are not env. Returns
// nil when there is nothing to inject, so spec.Env stays unset.
func buildExecEnv(system map[string]string, connections []*store.Connection) map[string]string {
	env := make(map[string]string, len(system)+len(connections))
	for name, value := range system {
		env[name] = value
	}
	for _, connection := range connections {
		if connection.Kind == store.ConnectionEnvVar {
			env[connection.Config.Env] = connection.Secret
		}
	}
	// a loop given a Claude login of its own uses it directly: the Claude
	// proxy admits only the loop's hub token, so it would refuse that one
	// (ADR-0058). Its claude's direct calls then carry its own login, not
	// the hub token, so they are its operator's to allow.
	if setsEnv(connections, "CLAUDE_CODE_OAUTH_TOKEN") {
		for _, name := range []string{"ANTHROPIC_BASE_URL", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"} {
			if !setsEnv(connections, name) {
				delete(env, name)
			}
		}
	}
	if len(env) == 0 {
		return nil
	}
	return env
}

// setsEnv reports whether an attached env-var connection sets name.
func setsEnv(connections []*store.Connection, name string) bool {
	return slices.ContainsFunc(connections, func(connection *store.Connection) bool {
		return connection.Kind == store.ConnectionEnvVar && connection.Config.Env == name
	})
}

// ClaudeProxyPath is where the loop listener serves the Claude proxy, the
// base URL a contained loop's claude sends its model requests to
// (ADR-0058).
const ClaudeProxyPath = "/claude"

// claudeProxyURL is the Claude proxy as the loop's workstation reaches it,
// beside its hub MCP endpoint, "" when the loop has none.
func (actor *Actor) claudeProxyURL() string { return actor.loopListenerURL(ClaudeProxyPath) }

// loopListenerURL is path on the loop listener as the loop's workstation
// reaches it, beside its hub MCP endpoint, "" when the loop has none.
func (actor *Actor) loopListenerURL(path string) string {
	if actor.deps.MCPEndpoint == nil || actor.loop.HubMCPToken == "" {
		return ""
	}
	url := actor.deps.MCPEndpoint(&actor.loop)
	if url == "" {
		return ""
	}
	return strings.TrimSuffix(url, "/mcp") + path
}

// ReservedMCPServer says whether no mcp-server connection may take name: it
// is one the hub's own server has in a loop's --mcp-config.
func ReservedMCPServer(name string) bool { return claude.ReservedMCPServer(name) }

// BrokerPath is where the loop listener serves a loop's brokered MCP
// servers, each at BrokerPath + its connection's name (#622).
const BrokerPath = "/mcp/connections/"

// EgressAskPath is where the loop listener takes a docker loop's ask for a
// host off its egress allowlist (#2043).
const EgressAskPath = "/egress/requests"

// mcpServers are the attached mcp-server connections as the servers a
// wake's --mcp-config gives claude besides the hub's (ADR-0043). A brokered
// one is named at the hub, under the loop's own hub MCP token, so the loop
// never holds its secret (#622); the hub adds it. Any other gets its secret
// itself: a workstation's loopback http server as a bearer token, a stdio
// server in the env var its config names.
func mcpServers(connections []*store.Connection, runtime, hubURL, hubToken string) []claude.MCPServerConfig {
	var servers []claude.MCPServerConfig
	for _, connection := range connections {
		if connection.Kind != store.ConnectionMCPServer {
			continue
		}
		server := claude.MCPServerConfig{
			Name:      connection.Name,
			Transport: connection.Config.Transport,
			URL:       connection.Config.URL,
			Command:   connection.Config.Command,
			Args:      connection.Config.Args,
		}
		switch {
		case connection.Brokered(runtime):
			server.URL = strings.TrimSuffix(hubURL, "/mcp") + BrokerPath + connection.Name
			server.Headers = map[string]string{"Authorization": "Bearer " + hubToken}
		// The secret goes to the server alone, never into claude's env,
		// which every Bash call of the loop inherits.
		case connection.Secret == "":
		case connection.Config.Transport == store.MCPTransportHTTP:
			server.Headers = map[string]string{"Authorization": "Bearer " + connection.Secret}
		case connection.Config.Transport == store.MCPTransportStdio:
			// a stdio server stored before it could name its env var
			// has nowhere to be handed its secret
			if connection.Config.Env != "" {
				server.Env = map[string]string{connection.Config.Env: connection.Secret}
			}
		}
		servers = append(servers, server)
	}
	return servers
}

// claudeToken reads the token of the loop's Claude login, treating a
// missing wiring as "unconfigured" rather than panicking a loop's goroutine.
func (actor *Actor) claudeToken(ctx context.Context) (string, error) {
	if actor.deps.ClaudeToken == nil {
		return "", nil
	}
	return actor.deps.ClaudeToken(ctx, actor.login())
}

// power carries out one operator power control, in the actor's goroutine.
// Every verb that takes the workstation away ends the running turn first, so
// a turn is never silently truncated, and the caller gets the resulting
// state rather than a promise.
func (actor *Actor) power(verb string) error {
	loopRuntime := actor.deps.runtimeFor(actor.loop.Runtime)
	if loopRuntime == nil {
		return fmt.Errorf("no %q runtime available", actor.loop.Runtime)
	}
	if !loopRuntime.HasWorkstation() {
		return runtime.ErrUnsupported
	}
	ctx, cancel := context.WithTimeout(context.Background(), powerTimeout)
	defer cancel()
	actor.powering = true
	defer func() { actor.powering = false }()

	if verb != PowerOn {
		// poweron is documented idempotent: it must not end a turn that is
		// running on a workstation which is already up
		actor.stopProcess(verb)
	}
	actor.publishWorkstationVerb(verb)
	// The workstation verbs below never start a claude process, so this
	// spec's prompt is only along for the ride; rendering it would cost a
	// fleet-wide read for text nothing here passes to anything.
	spec := actor.wakeSpec(actor.loop.CurrentSessionID == "", "", nil)

	// The operator's intent is recorded only once the verb it describes has
	// actually happened. A verb that fails leaves everything as it found it:
	// a failed halt must not suspend a loop whose workstation is still up,
	// and a failed power-on must not discard an off-intent that still holds.
	var err error
	switch verb {
	case PowerOff:
		if err = loopRuntime.Halt(ctx, actor.loop.ID); err == nil {
			actor.setWorkstationOff(true)
		}
	case PowerOn:
		// A turn in flight is running in the workstation, so it is up. Ensure
		// is not asked: it may replace a workstation whose image was rebuilt
		// (#715), which only a wake, with no turn in flight, may do.
		if actor.proc == nil {
			err = actor.ensure(ctx, loopRuntime, spec)
		}
		if err == nil {
			actor.setWorkstationOff(false)
		}
	case PowerRestart:
		if err = loopRuntime.Halt(ctx, actor.loop.ID); err == nil {
			err = actor.ensure(ctx, loopRuntime, spec)
		}
		if err == nil {
			actor.setWorkstationOff(false)
		}
	case PowerRecreate:
		if err = loopRuntime.Destroy(ctx, actor.loop.ID); err == nil {
			actor.forgetSession(ctx, store.EndReasonLost)
			err = actor.ensure(ctx, loopRuntime, spec)
		}
		if err == nil {
			actor.setWorkstationOff(false)
		}
	default:
		return fmt.Errorf("unknown power verb %q", verb)
	}

	actor.storeHubEvent("workstation_power", fmt.Sprintf(`{"verb":%q,"ok":%v}`, verb, err == nil))
	if err == nil {
		// the operator acted on the workstation: whatever it still is, the
		// verdict that follows starts the watch over
		actor.clearProblem(store.SymptomWorkstationDown, store.ClearedByOperator)
		actor.downSince = 0
		actor.watchDown()
	}
	if err != nil {
		if actor.loop.WorkstationOff {
			// still switched off, and still calmly so: the failed verb
			// changed nothing, and the caller gets the error
			actor.checkWorkstation()
		} else {
			actor.setWorkstationDown(DownReasonUnreachable, err.Error())
		}
		return err
	}
	if verb == PowerOff {
		actor.checkWorkstation() // publishes the calm off state
		return nil
	}
	actor.setWorkstationUp()
	// the machine is back: deliver what was said while it was away
	actor.drainStoredInbox()
	actor.pump()
	return nil
}

// stopProcess ends the claude process a power verb is about to pull the
// ground from under. It waits for stdout to close so the turn is recorded as
// it happened; if the process outlives the grace period the ordinary exit
// path picks it up later, by which time the verb has already run.
func (actor *Actor) stopProcess(verb string) {
	if actor.proc == nil {
		return
	}
	actor.log().Info("the running turn is ended", "by", verb)
	if verb == "kill" {
		actor.killProc(killedByOperator)
	} else {
		actor.killProc(endedByVerb + verb)
	}
	grace := time.NewTimer(procStopGrace)
	defer grace.Stop()
	for {
		select {
		case _, open := <-actor.procEvents:
			if !open {
				actor.handleProcExit()
				return
			}
		case <-grace.C:
			return
		}
	}
}

// forgetSession drops the loop's claude session, ending it for reason:
// recreate destroys the state it lived in, and a cloud loop's stop cuts it
// off, so the next wake starts fresh instead of failing to resume.
func (actor *Actor) forgetSession(ctx context.Context, reason string) {
	old := actor.loop.CurrentSessionID
	if old == "" {
		return
	}
	_ = actor.deps.Store.Sessions().End(ctx, old, reason, now())
	actor.loop.CurrentSessionID = ""
	actor.rotated = false
	_ = actor.deps.Store.Loops().SetRuntime(ctx, actor.loop.ID, "", 0)
	// the fill measurement described the forgotten session; left standing it
	// would force a pointless rotation as the new empty session's first turn
	actor.fillPct = 0
	actor.armed = false
	actor.rotateAsked = ""
	// and the rotation this session was asked for: recreate answers the
	// question it was asked — the session is gone — and a pending flag left
	// standing would have the next restart retire the healthy session that
	// replaced it
	actor.setRotationState(false, actor.handoffNote)
	actor.storeHubEvent("session_forgotten", fmt.Sprintf(`{"old_session":%q}`, old))
}

// setWorkstationOff records the operator's intent, in memory and in the DB,
// so it survives a restart — a health poll can't tell "switched off" from
// "died" (ADR-0021).
func (actor *Actor) setWorkstationOff(off bool) {
	actor.loop.WorkstationOff = off
	actor.offSnap.Store(off)
	if err := actor.deps.Store.Loops().SetWorkstationOff(
		context.Background(), actor.loop.ID, off, now()); err != nil {
		actor.log().Error("power intent not persisted", "err", err)
	}
}

// checkWorkstation polls the loop's workstation and maintains the
// workstation_down overlay. Bare loops answer statically up, so the uniform
// poll costs them nothing.
func (actor *Actor) checkWorkstation() {
	if actor.loop.WorkstationOff {
		// don't poll something the operator switched off: it is down, and
		// the reason is already known
		actor.wsDown = false
		actor.wsReason = ""
		actor.wsDetail = ""
		actor.healthSnap.Store(workstationSnap{Health: runtime.Health{Up: false, Detail: poweredOffDetail}})
		actor.readContainment()
		actor.watchDown()
		actor.publishState()
		actor.publishWorkstation()
		return
	}
	loopRuntime := actor.deps.runtimeFor(actor.loop.Runtime)
	if loopRuntime == nil {
		actor.setWorkstationDown(DownReasonUnreachable, fmt.Sprintf("no %q runtime available", actor.loop.Runtime))
		return
	}
	// one the move didn't stop, as when the hub went down in between
	actor.leavePlainContainer()
	if needsClaudeToken(loopRuntime) {
		token, err := actor.claudeToken(context.Background())
		switch {
		case err != nil:
			actor.setWorkstationDown(DownReasonUnreachable, err.Error())
			return
		case token == "":
			// A contained loop can't run without the operator token; say so
			// here too, so the poll doesn't overwrite it with "not found".
			actor.setWorkstationDown(DownReasonUnauthenticated, noClaudeTokenDetail(actor.login()))
			return
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), healthCheckTimeout)
	defer cancel()
	health, err := loopRuntime.Health(ctx, actor.loop.ID)
	if err == nil {
		actor.noteContainment(health)
	}
	switch {
	case err != nil:
		actor.setWorkstationDown(DownReasonUnreachable, err.Error())
	case health.Up:
		actor.setWorkstationUp()
	case actor.ensureRefusal != "":
		// docker's word on a stopped workstation says less than why the
		// wake would not start it
		actor.setWorkstationDown(DownReasonUnreachable, actor.ensureRefusal)
	case containmentKnown(health) && actor.moving() && !actor.moveTried:
		actor.setWorkstationDown(DownReasonContainmentPending, containmentPendingDetail)
	case health.Missing && !actor.wsEverUp:
		// never built: nothing has been lost
		actor.setWorkstationDown(DownReasonNotProvisioned, health.Detail)
	default:
		actor.setWorkstationDown(DownReasonUnreachable, health.Detail)
	}
}

// healthInterval jitters the poll so a fleet of actors spreads over the
// runtime's cache window instead of thundering against it at once.
func (actor *Actor) healthInterval() time.Duration {
	interval := actor.deps.WorkstationHealthInterval
	if interval <= 0 {
		interval = defaultHealthInterval
	}
	jitter := time.Duration((rand.Float64()*0.4 - 0.2) * float64(interval))
	return interval + jitter
}

// setWorkstationDown records a workstation that is not up, and why. Every
// reason but the two calm ones raises the workstation_down alert: a loop that
// has never been woken, or was just moved to gVisor, has lost nothing, and
// its next wake builds the machine.
func (actor *Actor) setWorkstationDown(reason, detail string) {
	actor.healthSnap.Store(workstationSnap{Health: runtime.Health{Up: false, Detail: detail}, reason: reason})
	alert := reason != DownReasonNotProvisioned && reason != DownReasonContainmentPending
	if actor.wsReason == reason && actor.wsDetail == detail && actor.wsDown == alert {
		return
	}
	raised := alert && !actor.wsDown
	actor.wsDown = alert
	actor.wsReason = reason
	actor.wsDetail = detail
	if raised {
		actor.storeHubEvent("workstation_down", fmt.Sprintf(`{"reason":%q,"detail":%q}`, reason, detail))
		actor.log().Warn("workstation down", "reason", reason, "detail", detail)
	}
	actor.watchDown()
	actor.publishState()
	actor.publishWorkstation()
}

func (actor *Actor) setWorkstationUp() {
	actor.wsEverUp = true
	if actor.loginRejected || actor.hubUnreachable {
		// the machine answering says nothing about the login, or about
		// whether its claude can reach the hub
		return
	}
	actor.healthSnap.Store(workstationSnap{Health: runtime.Health{Up: true}})
	if actor.wsReason == "" {
		// nothing changed, but a problem may still be open from before a
		// hub restart, when no verdict of this run saw the workstation down
		actor.watchDown()
		return
	}
	wasAlert := actor.wsDown
	actor.wsDown = false
	actor.wsReason = ""
	actor.wsDetail = ""
	if wasAlert {
		actor.storeHubEvent("workstation_up", "{}")
		actor.log().Info("workstation up")
	}
	actor.watchDown()
	actor.publishState()
	actor.publishWorkstation()
}

// workstationSnap is the last workstation verdict, published for reads from
// other goroutines: the health, and the down_reason when it is not up.
type workstationSnap struct {
	runtime.Health
	reason string
}

// DownReason says why the workstation is not up: nothing when it is,
// powered_off when the operator switched it off, and otherwise the reason
// the last poll or wake found.
func (actor *Actor) DownReason() string {
	snap, ok := actor.healthSnap.Load().(workstationSnap)
	switch {
	case !ok || snap.Up:
		return ""
	case actor.PoweredOff():
		return DownReasonPoweredOff
	case snap.reason == "":
		return DownReasonUnreachable
	}
	return snap.reason
}

// PoweredOff reports the operator's power-off intent (safe from any
// goroutine).
func (actor *Actor) PoweredOff() bool { return actor.offSnap.Load() }

// publishWorkstation announces the workstation's liveness on the bus. Sent
// when the verdict changes, not on every poll: the control room renders a
// state, not a heartbeat.
func (actor *Actor) publishWorkstation() {
	health := actor.WorkstationHealth()
	actor.deps.Bus.Publish(bus.Item{Kind: bus.KindWorkstation, LoopID: actor.loop.ID, Payload: map[string]any{
		"loop_id":     actor.loop.ID,
		"up":          health.Up,
		"down_reason": actor.DownReason(),
		"detail":      health.Detail,
		"containment": actor.WorkstationContainment(),
	}})
}

// publishWorkstationVerb announces that a power control has started, so the
// control room can show work in progress rather than a frozen button — a
// cold recreate can run for minutes and outlive the request's connection.
// The frame is the ordinary workstation one plus the verb under way.
func (actor *Actor) publishWorkstationVerb(verb string) {
	health := actor.WorkstationHealth()
	actor.deps.Bus.Publish(bus.Item{Kind: bus.KindWorkstation, LoopID: actor.loop.ID, Payload: map[string]any{
		"loop_id":     actor.loop.ID,
		"up":          health.Up,
		"down_reason": actor.DownReason(),
		"detail":      health.Detail,
		"verb":        verb,
	}})
}

// WorkstationHealth returns the last observed workstation health (safe from
// any goroutine; REST reads never touch the runtime).
func (actor *Actor) WorkstationHealth() runtime.Health {
	if snap, ok := actor.healthSnap.Load().(workstationSnap); ok {
		return snap.Health
	}
	return runtime.Health{Up: true}
}

// MCPReach is what a session's init said it can reach through MCP: every
// server the CLI connected or tried, and the tools each gave (#489). It is
// the evidence for what --strict-mcp-config promises, read rather than
// assumed.
type MCPReach struct {
	// SessionID is the session whose init this is.
	SessionID string
	Servers   []MCPServerReach
	// ToolCount counts the session's MCP tools; built-ins are not counted.
	ToolCount int
}

// MCPServerReach is one MCP server as the init reported it.
type MCPServerReach struct {
	Name string
	// Status is the CLI's word for it: connected, failed, pending, ...
	Status    string
	ToolCount int
}

// recordMCPReach keeps the init's MCP servers and tools, replacing the
// previous session's, and tells the control room they changed.
func (actor *Actor) recordMCPReach(init *claude.InitInfo) {
	reach := MCPReach{SessionID: actor.loop.CurrentSessionID, Servers: []MCPServerReach{}, ToolCount: init.MCPTools("")}
	for _, server := range init.MCPServers {
		reach.Servers = append(reach.Servers, MCPServerReach{Name: server.Name, Status: server.Status,
			ToolCount: init.MCPTools(server.Name)})
	}
	actor.mcpSnap.Store(reach)
	actor.deps.Bus.Publish(bus.Item{Kind: bus.KindLoopStatus, LoopID: actor.loop.ID, Payload: map[string]any{
		"loop_id": actor.loop.ID, "name": actor.loop.Name, "mcp_changed": true,
	}})
}

// setDoing keeps the doing a turn's [doing: …] trailer set, "" clearing it,
// and tells the control room so the Fleet row updates (#751). The same
// doing again changes nothing, so its age stays the age of the work; the
// store decides that, since only it holds the doing redacted and cut.
func (actor *Actor) setDoing(doing string) {
	changed, err := actor.deps.Store.Loops().SetDoing(context.Background(), actor.loop.ID, doing, now())
	if err != nil {
		actor.log().Error("record doing", "err", err)
		return
	}
	if !changed {
		return
	}
	actor.deps.Bus.Publish(bus.Item{Kind: bus.KindLoopStatus, LoopID: actor.loop.ID, Payload: map[string]any{
		"loop_id": actor.loop.ID, "name": actor.loop.Name, "doing_changed": true,
	}})
}

// MCPReach returns what the latest init in this hub run said the loop can
// reach through MCP, and false before any (safe from any goroutine).
func (actor *Actor) MCPReach() (MCPReach, bool) {
	reach, ok := actor.mcpSnap.Load().(MCPReach)
	return reach, ok
}

// --- helpers ---

func (actor *Actor) loopHadHistory() bool {
	turns, err := actor.deps.Store.Turns().ListByLoop(context.Background(), actor.loop.ID, 1)
	return err == nil && len(turns) > 0
}

// recentReplies are the loop's own words from its latest turns, for a
// fresh session's preamble. An errored turn's text is the hub's or the
// CLI's reason, not a reply, so it is left out (#1096).
func (actor *Actor) recentReplies() []string {
	turns, err := actor.deps.Store.Turns().ListByLoop(context.Background(), actor.loop.ID, recentTurnCount)
	if err != nil {
		return nil
	}
	// ListByLoop is newest-first; preamble wants oldest-first
	var out []string
	for i := len(turns) - 1; i >= 0; i-- {
		if turns[i].ResultText != "" && !turns[i].IsError {
			out = append(out, turns[i].ResultText)
		}
	}
	return out
}

// hubEventTypes are the types of the events the hub writes itself: what a
// loop was told, and the engine's own notes from before the rename and
// after it (ADR-0074). The control room shows them as a person's message
// and as the hub speaking.
var hubEventTypes = map[string]bool{"envelope": true, "spool": true, "rulo": true}

// streamEventType is the type a line of the CLI's stdout is stored under.
// The line names its own type, and anything in the workstation that can
// write to that stdout can write the line, so one that claims a type of
// the hub's own is stored as unparsed: it can't pass for what the loop was
// told, or for the hub's note.
func streamEventType(typ string) string {
	if hubEventTypes[typ] {
		return "unparsed"
	}
	return typ
}

func (actor *Actor) storeClaudeEvent(ev claude.Event) {
	event := &store.Event{
		LoopID:    actor.loop.ID,
		SessionID: actor.loop.CurrentSessionID,
		TS:        now(),
		Type:      streamEventType(ev.Type),
		Subtype:   ev.Subtype,
		Payload:   string(ev.Raw),
	}
	if actor.turn != nil {
		event.TurnID = actor.turn.ID
	}
	if _, err := actor.deps.Store.Events().Insert(context.Background(), event); err != nil {
		actor.log().Error("event insert", "err", err)
	}
	actor.deps.Bus.Publish(bus.Item{Kind: bus.KindAgentEvent, LoopID: actor.loop.ID, Payload: event})
}

func (actor *Actor) storeHubEvent(subtype, payload string) {
	actor.storeEventFull(store.EventTypeHub, subtype, payload)
}

func (actor *Actor) storeEventFull(typ, subtype, payload string) {
	event := &store.Event{
		LoopID:    actor.loop.ID,
		SessionID: actor.loop.CurrentSessionID,
		TS:        now(),
		Type:      typ,
		Subtype:   subtype,
		Payload:   payload,
	}
	if actor.turn != nil {
		event.TurnID = actor.turn.ID
	}
	if _, err := actor.deps.Store.Events().Insert(context.Background(), event); err != nil {
		actor.log().Error("event insert", "err", err)
	}
	actor.deps.Bus.Publish(bus.Item{Kind: bus.KindAgentEvent, LoopID: actor.loop.ID, Payload: event})
}

// DailyCapUntil returns when the loop's own daily cap lets it go, as last
// published: 0 while the cap doesn't hold (safe from any goroutine).
func (actor *Actor) DailyCapUntil() int64 { return actor.dailyCapSnap.Load() }

// State returns the last published loop state (safe from any goroutine).
func (actor *Actor) State() string {
	if state, ok := actor.stateSnap.Load().(string); ok {
		return state
	}
	return StateAsleep
}

func (actor *Actor) publishState() {
	state := actor.state
	if (state == StateAsleep || state == StateIdle) && actor.capped() {
		// a loop in its turn is still busy: the cap takes it at the turn's end
		state = StateCapped
	}
	if actor.loop.WorkstationOff {
		// switched off: really not running, so say so — but calmly, and
		// pause still outranks it as a fact about the loop itself
		state = StateWorkstationOff
	}
	if actor.paused {
		state = StatePaused
	}
	if actor.loop.ModelRefusal != "" {
		state = StateModelUnrecognized
	}
	if actor.wsDown {
		// the alert outranks everything: a dead workstation needs the operator
		state = StateWorkstationDown
	}
	actor.stateSnap.Store(state)
	actor.dailyCapSnap.Store(actor.dailyCapUntil())
	actor.limitSnap.Store(actor.usageLimitUntil)
	actor.limitedSnap.Store(actor.usageLimited())
	actor.releaseSnap.Store(actor.releaseAt)
	rehoming := actor.rehomePending()
	actor.rehomeSnap.Store(rehoming)
	actor.deps.Bus.Publish(bus.Item{Kind: bus.KindLoopStatus, LoopID: actor.loop.ID, Payload: map[string]any{
		"loop_id":  actor.loop.ID,
		"name":     actor.loop.Name,
		"state":    state,
		"rehoming": rehoming,
	}})
}

// rehomePending reports whether a rehome was asked for and has not landed
// yet: latched until the next quiet boundary, or its handoff turn running
// or draining. The row's rotate reason can't say so alone: it is written
// only when the handoff turn starts, and a move that fails leaves it set
// on a loop still on the host (#632).
func (actor *Actor) rehomePending() bool {
	return actor.rotateAsked == store.RotationReasonRehome ||
		actor.loop.RotatePending && actor.handoffReason == store.RotationReasonRehome
}

// Rehoming reports whether a rehome is pending, as last published (safe
// from any goroutine). It turns false when the move lands or fails, and
// after a restart that lost a rehome whose handoff turn never began.
func (actor *Actor) Rehoming() bool { return actor.rehomeSnap.Load() }

// How a loop's last try to run failed, as WakeFailure reports it for the
// first-run read (#1198). Each holds until a turn ends clean, or the
// operator pauses, resumes or kills the loop.
const (
	// WakeFailureWorkstation: the loop reads workstation_down for a reason
	// that is not calm. The cause is the loop's DownReason: unreachable,
	// unauthenticated or hub_unreachable, so the machine itself may be up.
	WakeFailureWorkstation = "workstation"
	// WakeFailureCrashed: the claude process died, and the loop waits on the
	// crash ladder to try again.
	WakeFailureCrashed = "crashed"
	// WakeFailureTurn: the last turn ended in an error.
	WakeFailureTurn = "first_turn"
)

// WakeFailure reports how the loop's last try to run failed, "" when it
// did not (safe from any goroutine). A workstation that is down outranks
// the rest, as it does in the loop's state. One down for a calm reason is
// not a failure, and reads "":
//   - switched off by the operator;
//   - not built yet, which the next wake does;
//   - stopped for a change of containment, until a wake is tried.
//
// The record is the actor's memory only, so a hub restart forgets it until
// the next try.
func (actor *Actor) WakeFailure() string {
	if actor.State() == StateWorkstationDown {
		switch actor.DownReason() {
		case DownReasonPoweredOff, DownReasonNotProvisioned, DownReasonContainmentPending:
			return ""
		}
		return WakeFailureWorkstation
	}
	failure, _ := actor.failSnap.Load().(string)
	return failure
}

// noteWakeFailure records how the loop's last try to run ended: "" for a
// turn that ended clean, or for the operator's own act on the loop.
func (actor *Actor) noteWakeFailure(failure string) { actor.failSnap.Store(failure) }

// EnsuringWorkstation reports whether a wake is ensuring the loop's
// workstation right now (safe from any goroutine): the build or pull that
// comes before the loop's state turns waking (#662).
func (actor *Actor) EnsuringWorkstation() bool { return actor.ensureSnap.Load() }

func (actor *Actor) log() *slog.Logger {
	if actor.deps.Logger == nil {
		return slog.Default()
	}
	return actor.deps.Logger.With("loop", actor.loop.Name)
}

func now() int64 { return time.Now().UnixMilli() }

// killedByOperator is what a turn the operator's kill ended says. Its batch
// is the one a crash does not say again.
const killedByOperator = "killed by the operator"

// endedByVerb begins what a turn a power verb ended says, the verb after it.
// Its batch is said again without counting as an attempt.
const endedByVerb = "ended by "

// awaitExit is the exit of the process whose output has closed. One that
// closes its output and lives on would hold the actor in its wait, deaf to
// every command, timer and message, so it is given the exit grace, then
// killed and given procStopGrace more. One that outlives even that is left
// to its runtime's kill, and the exit path goes on without it (#1247).
func (actor *Actor) awaitExit() claude.ExitInfo {
	proc := actor.proc
	exited := make(chan claude.ExitInfo, 1)
	go func() { exited <- proc.Wait() }()
	grace := time.NewTimer(actor.exitGrace())
	defer grace.Stop()
	select {
	case exit := <-exited:
		return exit
	case <-grace.C:
	}
	actor.log().Warn("claude closed its output and did not exit; killing it")
	if actor.killedFor == "" {
		actor.killedFor = "claude closed its output and did not exit, so the hub ended it"
	}
	_ = proc.Kill()
	grace.Reset(procStopGrace)
	select {
	case exit := <-exited:
		return exit
	case <-grace.C:
		actor.log().Error("claude outlived its kill; the loop goes on without it")
		return claude.ExitInfo{Code: -1}
	}
}

func (actor *Actor) exitGrace() time.Duration {
	if actor.deps.ExitGrace > 0 {
		return actor.deps.ExitGrace
	}
	return drainGrace
}

// killProc kills the claude process for why, which the turn it ends says
// in place of the process's own exit (#1096).
func (actor *Actor) killProc(why string) {
	actor.killedFor = why
	_ = actor.proc.Kill()
}

// exitReason is what a turn the claude process ended says, so the loop's
// page shows why it errored, not an empty row (#1096).
func exitReason(exit claude.ExitInfo, sessionLost bool) string {
	if sessionLost {
		return "the session could not be resumed; the loop goes on in a fresh one"
	}
	reason := fmt.Sprintf("claude exited (code %d) before the turn ended", exit.Code)
	if said := strings.TrimSpace(claude.LastLines(exit.Stderr, 300)); said != "" {
		reason += ": " + said
	}
	return reason
}

// newUUID returns a random v4 UUID (claude --session-id requires valid UUIDs).
func newUUID() string {
	var random [16]byte
	if _, err := crand.Read(random[:]); err != nil {
		panic(err)
	}
	random[6] = (random[6] & 0x0f) | 0x40
	random[8] = (random[8] & 0x3f) | 0x80
	dst := make([]byte, 32)
	hex.Encode(dst, random[:])
	return fmt.Sprintf("%s-%s-%s-%s-%s", dst[0:8], dst[8:12], dst[12:16], dst[16:20], dst[20:32])
}

// login is the Claude login the loop runs on, "" for the hub's default:
// its own, else its team's (ADR-0066).
func (actor *Actor) login() string {
	login, _ := actor.loop.Login()
	return login
}

// recordTurnEnd stores the end of a turn the result closes: its outcome,
// cost and usage, the failures and wake trailers it reports. finishTurn
// goes on from here to the loop's next state; a background turn that
// ran ahead of the hub's own stops here (#1709).
func (actor *Actor) recordTurnEnd(turn *store.Turn, res *claude.ResultInfo, loginRejected, limitRefused bool) {
	turn.EndedAt = now()
	turn.IsError = res.IsError
	turn.ResultText = res.ResultText
	// The CLI reports the session's running total, not this turn's price
	// (#191). The turn cost what the total gained, measured against the
	// store rather than a remembered value so a restart mid-session
	// prices the next turn correctly. Clamped at zero: a total that
	// failed to grow means nothing was spent — an errored turn repeats
	// the previous figure — never that a turn earned money back.
	// A cloud turn's result carries the hub's estimate of the turn
	// alone, and no running total (ADR-0059).
	if res.CostEstimated {
		turn.CostUSD, turn.CostEstimated = res.TurnCostUSD, true
	} else {
		turn.SessionCostUSD = res.CostUSD
		prior, err := actor.deps.Store.Turns().SessionCost(context.Background(), actor.loop.ID, turn.SessionID)
		if err != nil {
			// Price it as a first turn: the whole total. Wrong when the
			// session had earlier turns, and wrong in the direction that
			// shows up as too much rather than as free work.
			actor.log().Error("session cost unavailable", "err", err)
			prior = 0
		}
		cost := max(0, res.CostUSD-prior)
		turn.CostUSD = &cost
	}
	turn.InputTokens = res.Usage.InputTokens
	turn.OutputTokens = res.Usage.OutputTokens
	turn.CacheReadTokens = res.Usage.CacheReadTokens
	turn.CacheWriteTokens = res.Usage.CacheCreationTokens
	turn.ContextTokens = contextOccupancy(actor.lastCall)
	turn.DurationMS = res.DurationMS
	turn.Model = actor.activeModel
	if err := actor.deps.Store.Turns().Finish(context.Background(), turn); err != nil {
		actor.log().Error("turn finish", "err", err)
	}
	actor.spendStale = true
	actor.armDailyCap()
	actor.deps.Bus.Publish(bus.Item{Kind: bus.KindTurnResult, LoopID: actor.loop.ID, Payload: turn})
	actor.noteTurnEnd(turn.IsError && !loginRejected, turn.EndedAt)
	actor.watchSends()
	if actor.loop.Runtime == store.RuntimeCloud && actor.deps.CloudUsage != nil {
		actor.deps.CloudUsage.TurnEnded(actor.login())
	}
	switch {
	case loginRejected, limitRefused:
		// told by the workstation's state, or the loop's, instead
	case turn.IsError:
		actor.noteWakeFailure(WakeFailureTurn)
	default:
		actor.noteWakeFailure("")
	}

	// The final reply is the turn's status note (ADR-0026): stored and
	// published above, delivered to no conversation — a loop that wants
	// to say something sends it explicitly. Only the trailers are read
	// (the handoff turn's reply is a note to the loop's successor and
	// is not even that).
	if actor.wakeNoteCarried {
		// spent on this turn, before this turn's own ask can owe another
		actor.wakeNote, actor.wakeNoteCarried = nil, false
	}
	var wake NextWake
	if !res.IsError && !actor.handoffTurn {
		ask, asked := ParseTrailer(res.ResultText)
		var problem *WakeProblem
		ended := time.Now()
		wake, problem = ResolveWake(ask, asked, ended, time.Local,
			time.Duration(actor.loop.MinWakeSec)*time.Second, time.Duration(actor.loop.TickIntervalSec)*time.Second)
		if problem != nil {
			note := WakeProblemEnvelope(ended, *problem)
			actor.wakeNote = &note
		}
		if doing, set := ParseDoing(res.ResultText); set {
			actor.setDoing(doing)
		}
	}
	// A turn the usage limit refused ran nothing and asked for no wake, so
	// the loop's next tick stays where its last turn put it: rescheduled at
	// the interval, a long ask came due early (#1977).
	if actor.deps.OnTurnDone != nil && !actor.handoffTurn && !limitRefused {
		actor.deps.OnTurnDone(&actor.loop, wake)
	}
}
