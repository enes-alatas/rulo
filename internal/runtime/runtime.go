// Package runtime defines the SandboxRuntime seam (ADR-0004, ADR-0010,
// ADR-0017): where a loop's claude process actually runs. Implementations
// live in subpackages — bare (a host subprocess) today, docker (a long-lived
// container and volume per loop) at L1 — and the runner talks only to this
// interface.
//
// The seam is deliberately hub-free: it knows nothing of the store, the bus
// or the API, and everything crossing it is plain data. That is what keeps
// the service-era runner extraction a transport substitution rather than a
// redesign (ADR-0004).
package runtime

import (
	"context"
	"errors"

	"github.com/enes-alatas/rulo/internal/claude"
)

// ErrUnsupported is what a runtime returns for an operation its kind of
// workstation cannot do — halting the host it runs on, say.
var ErrUnsupported = errors.New("runtime: operation not supported")

// What GetFile refuses with, each for the loop to correct: a path that is
// not a file the loop owns, one that names no file, one that names
// something other than a regular file, and one over the caller's limit.
var (
	ErrNotOwned     = errors.New("runtime: not a file the loop owns")
	ErrNoSuchFile   = errors.New("runtime: no such file")
	ErrNotAFile     = errors.New("runtime: not a regular file")
	ErrFileTooLarge = errors.New("runtime: file over the limit")
)

// WorkstationHome is where a containerized runtime mounts the loop's volume
// and where its claude runs — the image convention fixed by ADR-0018. Bare
// loops have host workspaces instead.
const WorkstationHome = "/home/loop"

// The containments a docker loop's workstation can have (ADR-0077).
const (
	// ContainmentStandard is a plain docker container, which shares the
	// machine's kernel.
	ContainmentStandard = "standard"
	// ContainmentGVisor is a container under gVisor, whose own kernel
	// stands between the loop and the machine's.
	ContainmentGVisor = "gvisor"
)

// Spec is everything a runtime needs for one wake of one loop. Plain data —
// no live channels, no callbacks, no store types.
type Spec struct {
	LoopID   string
	LoopName string // for workstation naming and diagnostics

	// WorkDir is claude's working directory, in the runtime's own filesystem
	// (a host path for bare, an in-container path for docker). It must be
	// stable across wakes: sessions are keyed by cwd.
	WorkDir string

	// Workstation config (ADR-0017). Runtimes without a workstation to
	// provision (bare) ignore all three.
	Image string  // workstation image; never empty for runtimes that use it
	MemMB int     // workstation memory limit
	CPUs  float64 // workstation CPU limit
	// Containment is what a docker workstation runs under (ADR-0077),
	// ContainmentStandard when it is "". Other runtimes ignore it.
	Containment string

	Model  string
	Effort string // ""|low|medium|high|xhigh|max
	// NoSubagents denies the turn the Agent tool (#855).
	NoSubagents bool

	// Exactly one of SessionID (fresh session with a pre-chosen uuid) or
	// ResumeID (continue an existing session) is set.
	SessionID string
	ResumeID  string
	// Rotated says a fresh SessionID succeeds a session rotated by choice
	// (ADR-0022): the cloud runtime may carry it on in the cloud session
	// the last one ran in, cleared, rather than start another (#1278).
	// Other runtimes start every fresh session anew.
	Rotated bool

	AppendSystemPrompt string
	PartialMessages    bool

	// MCPConfig is the --mcp-config JSON connecting claude to the hub's MCP
	// endpoint as this loop ("" = none). It carries the loop's hub token, so
	// each runtime materializes it as a file in its own filesystem rather
	// than passing it through argv — the same ps-visibility rule Env
	// follows. Never logged.
	MCPConfig string

	// Env carries per-loop credentials into the workstation — the claude
	// OAuth token (#11) and secret env vars (#12). Never logged.
	Env map[string]string

	// Cloud is where a cloud loop's sessions start from; other runtimes
	// ignore it.
	Cloud CloudStart
}

// CloudStart is where a cloud loop's sessions start from (ADR-0061): its
// GitHub repo, as owner/name, and branch, checked by the hub before each
// start, both "" for a loop with no repo (#1712), and the claude.ai
// environment they run in. Login names the Claude login whose account
// the environment belongs to and the sessions run under, "" for the
// default (ADR-0061, #1078). It carries no
// credential: the loop's hub token is the environment's secret, and the
// login is a name the runtime reads the account by. Loop is the loop's
// name, which titles the sessions a start makes on claude.ai (#1283), ""
// for none.
type CloudStart struct {
	Repo, Branch, EnvironmentID string
	Login                       string
	Loop                        string
}

// Health is a workstation's liveness as the control room reports it.
type Health struct {
	Up     bool
	Detail string // human-readable reason when Up is false
	// Missing says the loop has no workstation at all: none has been built
	// yet, or it was removed. The caller, which knows whether the loop has
	// ever run, decides which (#55).
	Missing bool
	// Containment is what the workstation was made to run under, running
	// or stopped (ADR-0077), "" for a runtime that has none or a loop that
	// has no workstation.
	Containment string
}

// Runtime owns a loop's workstation: it provisions it, execs claude inside
// it with the runner holding that process's stdio, and watches it live.
//
// A workstation is long-lived (ADR-0017): it survives sleeps, orchestrator
// restarts and pauses, and goes away only with the loop. A wake is Ensure
// followed by Start; a sleep ends the Proc and nothing else.
type Runtime interface {
	// Kind names the implementation — "bare", "docker" — for logs and the
	// control room's containment badge.
	Kind() string

	// Preflight verifies the runtime is usable and returns the claude version
	// it will run, or "" when that can't be known yet (e.g. the docker
	// runtime before its image exists locally). Called once at boot; the
	// wirer treats failure as fatal for the default runtime and as a warning
	// for the others.
	Preflight(ctx context.Context) (version string, err error)

	// Ensure makes the loop's workstation exist and be ready to exec into.
	// Idempotent and called before every wake, so a workstation that died
	// while the loop slept comes back by itself. It is never called with a
	// turn in flight, so it may replace the workstation, keeping its home
	// (#715).
	Ensure(ctx context.Context, spec Spec) error

	// Start execs claude inside the workstation and hands back the live
	// process with its stdio attached. ctx governs the start attempt only:
	// the process outlives the call and is torn down through Proc.Kill, not
	// by cancelling ctx.
	Start(ctx context.Context, spec Spec) (Proc, error)

	// Reap cleans up an execution left behind by a previous orchestrator run.
	// pid is the Proc.PID the store recorded for the loop: above 0, an
	// execution was running when the hub went down; 0, none was. A runtime
	// may read it as only that, as docker does, or as a host pid, as bare
	// does. Called during boot recovery, before the loop's first wake.
	Reap(ctx context.Context, loopID string, pid int) error

	// Halt stops the workstation, keeping everything on it. The operator's
	// power-off control comes here; a halted workstation comes back with
	// Ensure, carrying its state. Runtimes with no workstation of their own
	// return ErrUnsupported.
	Halt(ctx context.Context, loopID string) error

	// Destroy removes the workstation and everything persisted inside it.
	// Loop deletion goes here, and so does the operator's recreate control —
	// deliberately never sleep or pause (ADR-0017).
	Destroy(ctx context.Context, loopID string) error

	// HasWorkstation reports whether the loop's workstation is a thing of
	// this runtime's own, separable from the loop: something that can be
	// halted, started and rebuilt while the loop lives on. False for bare,
	// where the workstation is the operator's host and the power controls
	// have nothing to act on.
	HasWorkstation() bool

	// Health reports whether the loop's workstation is up.
	Health(ctx context.Context, loopID string) (Health, error)

	// PutFile copies a file from the host into the loop's workstation at
	// path, readable by the loop, making the directory it goes in (#123).
	// It is how a file a message carries reaches a workstation with a
	// filesystem of its own. A runtime whose workstation is the host treats
	// a path equal to hostPath as already there.
	PutFile(ctx context.Context, loopID, hostPath, path string) error

	// GetFile reads a file the loop owns out of its workstation, whole, for
	// a message the loop sends with it (#123). A relative path is taken
	// from workDir, the loop's working directory in the runtime's own
	// filesystem. A file over limit bytes is refused with ErrFileTooLarge
	// before it is read. A runtime whose workstation is the host confines
	// the read to workDir: the host holds far more than the loop owns.
	GetFile(ctx context.Context, loopID, workDir, path string, limit int64) ([]byte, error)

	// ResolveModel reports the model id that model runs as under the claude
	// this runtime gives a loop by default, read from the init event of a run
	// that holds no credential and can reach nothing (ADR-0033). The run is
	// ended at init; ctx bounds it.
	ResolveModel(ctx context.Context, model string) (string, error)

	// CheckLogin asks the API, once, whether it accepts the login this
	// runtime gives a loop by default (ADR-0044): the setup-token, which a
	// runtime that needs one is handed as token, or the host's own login.
	// It is one haiku turn that can run no tool; ctx bounds it. An error is
	// a check that proved nothing either way.
	CheckLogin(ctx context.Context, token string) (claude.LoginCheck, error)
}

// Proc is a claude process running inside a workstation, speaking
// stream-json on stdio the runner owns.
type Proc interface {
	// Send writes one user message. Never call while a previous turn is in
	// flight; turn serialization is the caller's job.
	Send(text string) error
	// Events yields decoded stdout lines; closed when stdout closes.
	Events() <-chan claude.Event
	// CloseStdin asks claude to finish up and exit cleanly.
	CloseStdin() error
	Kill() error
	// Wait blocks until the process exits and returns its code and stderr tail.
	Wait() claude.ExitInfo
	// PID is above 0 for an execution boot-time reaping should hear of: the
	// engine stores it once the execution starts and clears it to 0 when it
	// exits, so a stored pid tells Reap one was running. It need not
	// identify the process (docker's is the exec client's). A runtime with
	// nothing to reap reports 0, as cloud does.
	PID() int
}
