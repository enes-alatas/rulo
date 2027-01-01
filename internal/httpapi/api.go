// Package httpapi exposes Rulo's REST + SSE surface and serves the web UI.
package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/enes-alatas/rulo/internal/bus"
	"github.com/enes-alatas/rulo/internal/figures"
	"github.com/enes-alatas/rulo/internal/githubapp"
	"github.com/enes-alatas/rulo/internal/gitws"
	"github.com/enes-alatas/rulo/internal/loop"
	"github.com/enes-alatas/rulo/internal/promptschat"
	"github.com/enes-alatas/rulo/internal/roomtext"
	"github.com/enes-alatas/rulo/internal/route"
	"github.com/enes-alatas/rulo/internal/runtime"
	"github.com/enes-alatas/rulo/internal/sched"
	"github.com/enes-alatas/rulo/internal/store"
	"github.com/enes-alatas/rulo/internal/surface"
	"github.com/enes-alatas/rulo/internal/users"
	"github.com/enes-alatas/rulo/internal/version"
)

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,31}$`)

type Server struct {
	Store   store.Store
	Bus     *bus.Bus
	Manager *loop.Manager
	Router  *route.Router
	Sched   *sched.Scheduler
	// Models is the model list the dropdowns offer, with what each name
	// runs as on this hub (ADR-0033).
	Models *loop.Models
	// ModelLists is each Claude login's model list, which "read now"
	// reads (ADR-0076).
	ModelLists *loop.ModelLists
	// LoginChecker asks the API whether it accepts the default runtime's
	// login, when a setup-token is saved and when the operator asks
	// (ADR-0044). Nil runs no check.
	LoginChecker *loop.LoginChecker
	// PlanCap judges each Claude login's plan cap (ADR-0047, ADR-0060): the
	// plan-usage read reports them, and a threshold change or a Resume now
	// re-judges them. Required: a serving hub always has one, and the
	// handlers that read it do not check.
	PlanCap *loop.PlanCap
	// PlanUsage keeps each Claude login's plan usage, the one the loops
	// observe into, so the operator's "reading is out of date" is ordered
	// with their observations (#1870). Required, as PlanCap is.
	PlanUsage *loop.PlanUsage
	// Figures reads each loop's numbers back from the operator's Langfuse
	// (ADR-0064, #1300). Optional: without it the figures route answers off.
	Figures *figures.Reader
	// Users signs users in and keeps their sessions (ADR-0048). Required:
	// the guard reads every session cookie through it.
	Users *users.Users
	// Surfaces are the chat platforms loops can be reachable on (ADR-0029),
	// by kind (store.SurfaceTelegram, store.SurfaceSlack). A kind the hub
	// runs without is absent, and an empty map is a hub with none.
	Surfaces  map[string]surface.Surface
	DataDir   string
	ClaudeVer string
	// Build is which Rulo this is, served verbatim by /api/version so a bug
	// report and the control room name the same build.
	Build version.Info
	// DefaultRuntime is the kind loops get when a create request doesn't
	// name one (ADR-0017: docker whenever the daemon is reachable; `auto`
	// refuses to start rather than choosing bare for the operator).
	DefaultRuntime string
	// BareAllowed is whether this hub was started with --runtime bare or
	// --allow-bare — the second is how a docker-default fleet keeps the
	// per-loop bare escape hatch ADR-0017 describes. A
	// bare loop runs uncontained under the operator's own account, so asking
	// for one is a decision taken when the hub is started, by the person at
	// the terminal — not one the control room can make later on their behalf
	// (ADR-0017, #240). Loops created before it was set keep running: this
	// gates creation, not execution.
	BareAllowed bool
	// RuntimeAvailable answers whether a runtime kind can host a new loop
	// right now; wired in cmd so this package stays free of runtime imports.
	RuntimeAvailable func(ctx context.Context, kind string) error
	// GVisorReady says why a workstation can't run under gVisor on this
	// machine, nil when it can (ADR-0077). Choosing gVisor asks it.
	GVisorReady func(ctx context.Context) error
	// LoopListenerReachable answers whether a docker workstation can reach
	// the loop listener; an error is the reason, naming the fix (#474). A
	// docker loop that cannot would come up looking healthy and never talk.
	LoopListenerReachable func(ctx context.Context) error
	// SecretsChanged is called after a write that adds, replaces or removes
	// a secret value, so the redactor reloads at once instead of
	// serving its ttl out with a value it has never seen (#150). Wired in
	// cmd; nil in tests that do not care.
	SecretsChanged func(ctx context.Context)
	// RedactStored has the redactor hold the values in also, keyed by the
	// name each is shown under, until until, so what is written after the
	// call is masked on the way in; then it masks them and every secret the
	// redactor holds in each event stored from since on (Unix ms). A
	// management tool that takes a credential calls it, since the calling
	// turn stores the value with no order against the call (ADR-0067).
	// Wired in cmd; nil in tests that do not care.
	RedactStored func(ctx context.Context, since int64, until time.Time, also map[string]string)
	// OperatorToken is the credential a request must carry to be the
	// operator's (ADR-0030). Empty is not an open API but a closed one:
	// every guarded route answers 401, because a hub with no token must not
	// admit a caller who also presents nothing. cmd always mints one.
	OperatorToken string
	// ListenAddr is the address the API is served on, which is what a
	// legitimate Host header and Origin name. Empty accepts the loopback
	// spellings only.
	ListenAddr string
	// TrustedHosts are additional Host and Origin values this hub answers
	// to, for the operator who put it behind a proxy: that proxy's name is
	// one the hub cannot guess and must not accept blindly. Each entry is a
	// host, optionally with a port.
	TrustedHosts []string
	// PublicURL is the address people open the control room at, from
	// --public-url, as OriginOf reads it. A link the hub hands out is built
	// from it. "" when the operator named none: the hub can't tell.
	PublicURL string
	// Egress is the docker runtime's egress wall, which the operator's
	// extra hosts are applied to (#542). Nil on a hub that wires none: the
	// list is still stored and served, and applies to nothing.
	Egress EgressWall
	// TraceRelay applies the Langfuse settings to the trace relay (ADR-0064).
	// Nil on a hub that wires none: the settings are still stored, served
	// and given to sessions, and the relay keeps what it last took.
	TraceRelay func(ctx context.Context, langfuse store.Langfuse) error
	// CloudListener is the cloud listener's switch (ADR-0056). Nil
	// on a hub that wires none: the page reads it as off and can't open it.
	CloudListener CloudListener
	// PromptsChat fetches the bots the operator imports (ADR-0063). Nil on
	// a hub that wires none: an import is refused.
	PromptsChat promptschat.Fetcher
	// CloudHooks takes the posts of cloud loops' hooks on the cloud
	// listener (ADR-0059). Nil on a hub that wires none: the route is 404.
	CloudHooks CloudHooks
	// CloudLoopbackAddress accepts a plain-HTTP loopback public address,
	// which no cloud session can reach. Only tests set it
	// (--cloud-loopback-address).
	CloudLoopbackAddress bool
	// CloudGate is told each check of the public address, which wakes or
	// holds the cloud loops, and asks for one before a cloud loop wakes
	// (ADR-0056). Nil records nowhere.
	CloudGate *loop.CloudGate
	// CloudSignIn runs the CLI's login for the account cloud loops spend,
	// and CloudAccounts checks it (ADR-0056). Nil on a hub that wires
	// none: the page can't sign in.
	CloudSignIn   CloudSignIn
	CloudAccounts CloudAccountChecker
	// ClaudeAPIBase is Anthropic's API, which the Claude proxy forwards a
	// contained loop's model requests to (ADR-0058).
	ClaudeAPIBase string
	// LoginLocks holds a Claude login while it is replaced or removed, so a
	// refresh of its token never writes back over the change (ADR-0058,
	// ADR-0060). Nil holds nothing.
	LoginLocks LoginLocks
	// CloudEnvironments lists the account's cloud environments for
	// Settings → Cloud's pick (ADR-0059). Nil on a hub that wires none:
	// the page falls back to a pasted ID.
	CloudEnvironments CloudEnvironments
	// CloudSessions reads each cloud loop's session link. Nil on a hub
	// that wires none: the view carries no link.
	CloudSessions CloudSessions
	// GitHubApps mints the installation tokens of github-app connections
	// (#887). Nil on a hub that wires none: the token route answers 404,
	// and a new key or a revoke has no cached token to drop.
	GitHubApps *githubapp.Minter
	// EgressFlag is --egress-allow as this hub was started with it, which
	// seeded the stored list on the first start (#542); nil when the hub
	// was started without the flag.
	EgressFlag []string
	Log        *slog.Logger
	WebFS      fs.FS // embedded UI dist; may be nil in dev

	// settingsMu serializes the read-validate-write of paired settings, so
	// two concurrent PUTs cannot interleave into an inverted stored pair.
	settingsMu sync.Mutex
	// rulesMu serializes fleet-rule writes: the section cap is checked
	// against the whole enabled set, so two writes must not interleave
	// between the check and the store.
	rulesMu sync.Mutex
	// egressMu serializes changes to the extra egress hosts, the hub's and
	// the teams': each reads the stored lists before writing or applying
	// them, and the proxy must take them in the order they were stored.
	egressMu sync.Mutex
	// attachMu serializes changes to which env-vars and github-apps a loop
	// holds: creating a private env-var and attaching a connection each
	// read the loop's connections before writing, and two interleaving
	// could leave two env-vars setting one variable, or two GitHub
	// identities.
	attachMu sync.Mutex
	// connectionChecks caps how many connection checks each caller
	// starts a minute (#1323).
	connectionChecks checkLimiter
	// cloudEnvironmentMu serializes changes to the chosen environment: a
	// confirm reads it and the list to paste before it writes.
	cloudEnvironmentMu sync.Mutex
	// teamEditMu serializes team edits from reading the team to writing
	// it: each compares the login it read with the one it wrote to say
	// which loops to refresh, and the login locks it takes may differ.
	teamEditMu sync.Mutex
	// claudeProxyRefusals are the requests the Claude proxy has refused
	// and logged, so each is logged once (#1997).
	claudeProxyRefusals proxyRefusals
	// cloudChecks are the address-check values issued and not yet seen
	// back on the cloud listener (ADR-0056).
	cloudChecks cloudChecks
	// oauthCodes are the codes agent sign-in's approvals have handed out
	// (ADR-0067), held for a minute.
	oauthCodes oauthCodes
	// cloudCheck is the last check of the public address.
	cloudCheck cloudCheckState
	// cloudAccountCheck is the last account check.
	cloudAccountCheck cloudAccountCheckState
	// cloudLoopChecks are the cloud loops' setup checks under way.
	cloudLoopChecks cloudLoopChecks
	// cloudRefusedLogged is when the cloud listener last logged a request
	// it refused for its token, in Unix ms: at most one a minute.
	cloudRefusedLogged atomic.Int64
	// cloudAttaching holds the id of each cloud loop whose file is on its
	// way in: one at a time per loop (ADR-0073).
	cloudAttaching sync.Map
}

func (server *Server) Handler() http.Handler {
	// Every /api route is behind the guard: a route that is added later and
	// forgets to authenticate is the failure this shape makes impossible
	// (#239).
	return server.guard(server.routes().ServeMux)
}

// routes registers every route the operator listener serves.
func (server *Server) routes() *routeMux {
	mux := &routeMux{ServeMux: http.NewServeMux(), wrap: server.recordingChange}

	mux.HandleFunc("GET /api/health", server.handleHealth)
	mux.HandleFunc("GET /api/version", server.handleVersion)
	mux.HandleFunc("GET /api/loops", server.handleListLoops)
	mux.HandleFunc("POST /api/loops", server.handleCreateLoop)
	mux.HandleFunc("GET /api/import/prompts-chat", server.handleImportPromptsChat)
	mux.HandleFunc("GET /api/import/prompts-chat/team", server.handleImportPromptsChatTeam)
	mux.HandleFunc("POST /api/import/prompts-chat/team", server.handleImportTeam)
	mux.HandleFunc("GET /api/loops/{name}", server.handleGetLoop)
	mux.HandleFunc("PATCH /api/loops/{name}", server.handlePatchLoop)
	mux.HandleFunc("DELETE /api/loops/{name}", server.handleDeleteLoop)
	mux.HandleFunc("POST /api/loops/{name}/pause", server.handlePause)
	mux.HandleFunc("POST /api/loops/{name}/resume", server.handleResume)
	mux.HandleFunc("POST /api/loops/{name}/wake", server.handleWake)
	mux.HandleFunc("POST /api/loops/{name}/kill", server.handleKill)
	mux.HandleFunc("POST /api/loops/{name}/rotate", server.handleRotate)
	mux.HandleFunc("POST /api/loops/{name}/rehome", server.handleRehome)
	mux.HandleFunc("POST /api/loops/{name}/cloud/token", server.handleRotateCloudToken)
	mux.HandleFunc("GET /api/loops/{name}/cloud/setup", server.handleGetCloudLoopSetup)
	mux.HandleFunc("POST /api/loops/{name}/cloud/allowlist/confirm", server.handleConfirmCloudLoopAllowlist)
	mux.HandleFunc("POST /api/loops/{name}/cloud/check", server.handleCheckCloudLoop)
	mux.HandleFunc("POST /api/loops/{name}/workstation/restart", server.handlePower(loop.PowerRestart))
	mux.HandleFunc("POST /api/loops/{name}/workstation/poweroff", server.handlePower(loop.PowerOff))
	mux.HandleFunc("POST /api/loops/{name}/workstation/poweron", server.handlePower(loop.PowerOn))
	mux.HandleFunc("POST /api/loops/{name}/workstation/recreate", server.handlePower(loop.PowerRecreate))
	mux.HandleFunc("POST /api/loops/{name}/problems/{symptom}/acknowledge", server.handleAcknowledge)
	mux.HandleFunc("POST /api/loops/{name}/message", server.handleLoopMessage)
	mux.HandleFunc("GET /api/loops/{name}/events", server.handleLoopEvents)
	mux.HandleFunc("GET /api/loops/{name}/turns", server.handleLoopTurns)
	mux.HandleFunc("GET /api/loops/{name}/figures", server.handleLoopFigures)
	mux.HandleFunc("GET /api/loops/{name}/telegram/status", server.handleTelegramStatus)
	mux.HandleFunc("GET /api/loops/{name}/slack/status", server.handleSlackStatus)
	mux.HandleFunc("PUT /api/loops/{name}/owner", server.handlePutOwner)
	mux.HandleFunc("GET /api/loops/{name}/owner/candidates", server.handleOwnerCandidates)
	mux.HandleFunc("GET /api/loops/{name}/rooms", server.handleListRooms)
	mux.HandleFunc("PUT /api/loops/{name}/rooms", server.handlePutRoom)
	mux.HandleFunc("DELETE /api/loops/{name}/rooms/{surface}/{room}", server.handleDeleteRoom)
	mux.HandleFunc("GET /api/activity", server.handleActivity)
	mux.HandleFunc("GET /api/changes", server.handleChanges)
	mux.HandleFunc("GET /api/attachments/{id}", server.handleAttachment)
	mux.HandleFunc("POST "+uploadPath, server.handleUpload)
	mux.HandleFunc("GET /api/undelivered", server.handleUndelivered)
	mux.HandleFunc("POST /api/messages/{id}/retry", server.handleRetrySend)
	mux.HandleFunc("POST /api/messages/{id}/dismiss", server.handleDismissSend)
	mux.HandleFunc("GET /api/loops/{name}/conversation", server.handleLoopConversation)
	mux.HandleFunc("GET /api/loops/{name}/conversations", server.handleLoopConversations)
	mux.HandleFunc("GET /api/connections", server.handleListConnections)
	mux.HandleFunc("POST /api/connections", server.handleCreateConnection)
	mux.HandleFunc("GET /api/connections/{name}", server.handleGetConnection)
	mux.HandleFunc("DELETE /api/connections/{name}", server.handleDeleteConnection)
	mux.HandleFunc("POST /api/connections/{name}/share", server.handleShareConnection)
	mux.HandleFunc("PUT /api/connections/{name}/secret", server.handleRotateConnection)
	mux.HandleFunc("POST /api/connections/{name}/revoke", server.handleRevokeConnection)
	mux.HandleFunc("POST /api/connections/{name}/check", server.handleCheckConnection)
	mux.HandleFunc("GET /api/connections/{name}/events", server.handleConnectionEvents)
	mux.HandleFunc("GET /api/loops/{name}/connection-events", server.handleLoopConnectionEvents)
	mux.HandleFunc("PUT /api/loops/{name}/connections/{connection}", server.handleLoopConnection(true))
	mux.HandleFunc("DELETE /api/loops/{name}/connections/{connection}", server.handleLoopConnection(false))
	mux.HandleFunc("PUT /api/teams/{team}/connections/{connection}", server.handleTeamConnection(true))
	mux.HandleFunc("DELETE /api/teams/{team}/connections/{connection}", server.handleTeamConnection(false))
	mux.HandleFunc("GET /api/channels", server.handleListChannels)
	mux.HandleFunc("POST /api/channels", server.handleCreateChannel)
	mux.HandleFunc("GET /api/channels/{name}", server.handleGetChannel)
	mux.HandleFunc("GET /api/channels/{name}/messages", server.handleChannelMessages)
	mux.HandleFunc("POST /api/channels/{name}/messages", server.handleChannelPost)
	mux.HandleFunc("PATCH /api/channels/{name}", server.handlePatchChannel)
	mux.HandleFunc("DELETE /api/channels/{name}", server.handleDeleteChannel)
	mux.HandleFunc("PUT /api/channels/{name}/loops/{loop}", server.handleChannelLoop(true))
	mux.HandleFunc("DELETE /api/channels/{name}/loops/{loop}", server.handleChannelLoop(false))
	mux.HandleFunc("GET /api/channels/{name}/chats/found", server.handleFoundChats)
	mux.HandleFunc("PUT /api/channels/{name}/chat", server.handlePutChat)
	mux.HandleFunc("DELETE /api/channels/{name}/chat", server.handleDeleteChat)
	mux.HandleFunc("PUT /api/channels/{name}/chat/members/{loop}", server.handlePutChatMember)
	mux.HandleFunc("POST /api/channels/{name}/chat/members/{loop}/join", server.handleJoinChat)
	mux.HandleFunc("GET /api/teams", server.handleListTeams)
	mux.HandleFunc("POST /api/teams", server.handleCreateTeam)
	mux.HandleFunc("GET /api/teams/order", server.handleGetTeamOrder)
	mux.HandleFunc("PUT /api/teams/order", server.handlePutTeamOrder)
	mux.HandleFunc("GET /api/teams/{name}", server.handleGetTeam)
	mux.HandleFunc("PATCH /api/teams/{name}", server.handlePatchTeam)
	mux.HandleFunc("DELETE /api/teams/{name}", server.handleDeleteTeam)
	mux.HandleFunc("GET /api/settings", server.handleGetSettings)
	mux.HandleFunc("GET /api/onboarding", server.handleOnboarding)
	mux.HandleFunc("GET /api/plan-usage", server.handlePlanUsage)
	mux.HandleFunc("POST /api/plan-cap/resume", server.handleResumePlanCap)
	mux.HandleFunc("POST /api/plan-cap/cap-again", server.handleCapAgain)
	mux.HandleFunc("POST /api/plan-usage/clear", server.handleClearPlanUsage)
	mux.HandleFunc("POST /api/onboarding/harness-check", server.handleLoginCheck)
	mux.HandleFunc("POST /api/onboarding/skip-surface", server.handleSkipSurface)
	mux.HandleFunc("PUT /api/settings", server.handlePutSettings)
	mux.HandleFunc("GET /api/settings/egress", server.handleGetEgress)
	mux.HandleFunc("POST /api/settings/egress/hosts", server.handleAddEgressHost)
	mux.HandleFunc("DELETE /api/settings/egress/hosts/{entry}", server.handleRemoveEgressHost)
	mux.HandleFunc("POST /api/settings/egress/hosts/remove", server.handleRemoveEgressHosts)
	mux.HandleFunc("GET /api/egress-requests", server.handleListEgressRequests)
	mux.HandleFunc("GET /api/egress-requests/{id}", server.handleGetEgressRequest)
	mux.HandleFunc("POST /api/egress-requests/{id}/allow", server.handleAllowEgressRequest)
	mux.HandleFunc("POST /api/egress-requests/{id}/reject", server.handleRejectEgressRequest)
	mux.HandleFunc("POST /api/egress-requests/{id}/reopen", server.handleReopenEgressRequest)
	mux.HandleFunc("GET /api/settings/langfuse", server.handleGetLangfuse)
	mux.HandleFunc("PUT /api/settings/langfuse", server.handlePutLangfuse)
	mux.HandleFunc("GET /api/settings/cloud", server.handleGetCloudSettings)
	mux.HandleFunc("PUT /api/settings/cloud/address", server.handleSetCloudAddress)
	mux.HandleFunc("DELETE /api/settings/cloud/address", server.handleClearCloudAddress)
	mux.HandleFunc("POST /api/settings/cloud/check", server.handleCheckCloudAddress)
	mux.HandleFunc("PUT /api/settings/cloud/listener", server.handleSwitchCloudListener)
	mux.HandleFunc("GET "+manageSignInPath, server.handleGetManageSignIn)
	mux.HandleFunc("PUT "+manageSignInPath, server.handlePutManageSignIn)
	mux.HandleFunc("POST "+oauthAuthorizationPath, server.handleOAuthAuthorization)
	mux.HandleFunc("POST "+oauthApprovalPath, server.handleOAuthApproval)
	mux.HandleFunc("GET /api/claude-logins", server.handleListClaudeLogins)
	mux.HandleFunc("POST /api/claude-logins", server.handleAddClaudeLogin)
	mux.HandleFunc("DELETE /api/claude-logins/{name}", server.handleRemoveClaudeLogin)
	mux.HandleFunc("POST /api/claude-logins/{name}/sign-in", server.handleStartClaudeLoginSignIn)
	mux.HandleFunc("POST /api/claude-logins/{name}/sign-in/code", server.handleFinishClaudeLoginSignIn)
	mux.HandleFunc("POST /api/claude-logins/{name}/check", server.handleCheckClaudeLogin)
	mux.HandleFunc("POST /api/claude-logins/{name}/sign-out", server.handleSignOutClaudeLogin)
	mux.HandleFunc("GET /api/settings/cloud/environments", server.handleListCloudEnvironments)
	mux.HandleFunc("PUT /api/settings/cloud/environment", server.handleChooseCloudEnvironment)
	mux.HandleFunc("DELETE /api/settings/cloud/environment", server.handleClearCloudEnvironment)
	mux.HandleFunc("POST /api/settings/cloud/environment/confirm", server.handleConfirmCloudAllowlist)
	mux.HandleFunc("GET /api/rules", server.handleListRules)
	mux.HandleFunc("POST /api/rules", server.handleCreateRule)
	mux.HandleFunc("PATCH /api/rules/{id}", server.handlePatchRule)
	mux.HandleFunc("DELETE /api/rules/{id}", server.handleDeleteRule)
	mux.HandleFunc("GET /api/models", server.handleListModels)
	mux.HandleFunc("POST /api/models/read", server.handleReadModelList)
	mux.HandleFunc("POST /api/models/custom", server.handleAddCustomModel)
	mux.HandleFunc("PATCH /api/models/custom/{id}", server.handlePatchCustomModel)
	mux.HandleFunc("DELETE /api/models/custom/{id}", server.handleDeleteCustomModel)
	mux.HandleFunc("GET /api/telegram/senders", server.handleListSenders)
	mux.HandleFunc("POST /api/telegram/senders/{id}/allow", server.handleSenderStatus(store.SenderAllowed))
	mux.HandleFunc("POST /api/telegram/senders/{id}/block", server.handleSenderStatus(store.SenderBlocked))
	mux.HandleFunc("DELETE /api/telegram/senders/{id}", server.handleDeleteSender)
	mux.HandleFunc("GET /api/slack/senders", server.handleListSlackSenders)
	mux.HandleFunc("POST /api/slack/senders/{id}/allow", server.handleSlackSenderStatus(store.SenderAllowed))
	mux.HandleFunc("POST /api/slack/senders/{id}/block", server.handleSlackSenderStatus(store.SenderBlocked))
	mux.HandleFunc("DELETE /api/slack/senders/{id}", server.handleDeleteSlackSender)
	mux.HandleFunc("POST /api/workspace/inspect", server.handleWorkspaceInspect)
	mux.HandleFunc("GET /api/stream", server.handleGlobalStream)
	mux.HandleFunc("GET /api/loops/{name}/stream", server.handleLoopStream)
	// The two routes that establish and end a session rather than use one;
	// the guard lets them past the credential check and nothing else.
	mux.HandleFunc("POST /api/login", server.handleLogin)
	mux.HandleFunc("POST /api/logout", server.handleLogout)
	mux.HandleFunc("GET "+mePath, server.handleMe)
	mux.HandleFunc("POST "+mePasswordPath, server.handleMePassword)
	mux.HandleFunc("GET "+meLinksPath, server.handleListLinks)
	mux.HandleFunc("POST "+meLinkCodePath, server.handleLinkCode)
	mux.HandleFunc("GET "+meLinksWaitingPath, server.handleListWaitingLinks)
	mux.HandleFunc("DELETE "+meLinksPath+"/{surface}", server.handleRemoveLink)
	mux.HandleFunc("GET "+linkChangesPath, server.handleLinkChanges)
	// The hub's users, which only an owner manages (ADR-0048).
	mux.HandleFunc("GET /api/users", server.handleListUsers)
	mux.HandleFunc("POST /api/users", server.handleAddUser)
	mux.HandleFunc("POST /api/users/{name}/reset", server.handleResetUser)
	mux.HandleFunc("PATCH /api/users/{name}", server.handleSetUserRole)
	mux.HandleFunc("DELETE /api/users/{name}", server.handleRemoveUser)
	mux.HandleFunc("DELETE /api/users/{name}/links/{surface}", server.handleRemoveUserLink)
	// The tokens an operator's agent holds (ADR-0067), an admin's to manage.
	mux.HandleFunc("GET "+managementTokensPath, server.handleListManagementTokens)
	mux.HandleFunc("POST "+managementTokensPath, server.handleMintManagementToken)
	mux.HandleFunc("DELETE "+managementTokensPath+"/{id}", server.handleRevokeManagementToken)
	mux.HandleFunc("POST /api/users/{name}/block", server.handleUserSenders(store.SenderBlocked))
	mux.HandleFunc("POST /api/users/{name}/unblock", server.handleUserSenders(store.SenderAllowed))
	mux.HandleFunc("GET /api/strangers", server.handleIgnoredStrangers)
	mux.HandleFunc("DELETE /api/strangers/{surface}/pause", server.handleLiftLinkPause)

	// /mcp and the brokered servers under it live on the loop listener
	// alone (#238, #622). Saying so explicitly matters because of what is
	// registered next: the UI's catch-all would otherwise answer these paths
	// with index.html in a build that embeds the control room, so the
	// endpoints would look moved in tests and alive in production.
	mux.HandleFunc("/mcp", http.NotFound)
	mux.HandleFunc("/mcp/", http.NotFound)
	// The management MCP (ADR-0067) is served here for an agent on the
	// operator's machine, outside the guard's token check: it takes a
	// management token, which every /api route refuses.
	mux.HandleFunc(manageMCPPath, server.manageOnOperatorListener())
	// Where an agent that signs in starts (ADR-0067): 404 until an admin
	// switches agent sign-in on, registered here so the control room's
	// catch-all never answers them.
	mux.HandleFunc(protectedResourcePath, server.manageMetadataOnOperatorListener())
	mux.HandleFunc(authServerMetadataPath, server.manageMetadataOnOperatorListener())
	mux.HandleFunc(oauthRegisterPath, server.oauthOnOperatorListener(server.handleOAuthRegister))
	mux.HandleFunc(oauthTokenPath, server.oauthOnOperatorListener(server.handleOAuthToken))

	// Registered in every build, not just one that embeds the control
	// room, so tier 2 sees what the shipped binary answers (#245).
	mux.HandleFunc("/api/", server.apiFallback(mux.ServeMux))
	if server.WebFS != nil {
		mux.HandleFunc("/", server.handleUI)
	}
	return mux
}

// MCPHandler is the loop-facing half of the hub, served on its own listener
// (#238). Workstations are allowed to reach this port and no other, so the
// operator's API and control room are unreachable from inside a workstation
// at the network layer, before any question of authentication. Nothing but
// the MCP endpoint and a loop's own asks for an egress host is routed here:
// every other path is 404 and never reaches the API mux.
func (server *Server) MCPHandler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/mcp", server.mcpHandler(everyLoop))
	mux.Handle(loop.BrokerPath, server.brokerHandler())
	mux.HandleFunc("POST "+loop.EgressAskPath, server.handleAskEgress)
	return mux
}

// --- helpers ---

// jsonErr answers code with msg, the hub's sentence, filled in with args.
func (server *Server) jsonErr(w http.ResponseWriter, code int, msg string, args ...any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": roomSentence(msg, args...)})
}

// roomSentence fills in a sentence the room shows. The format is the hub's
// words, so its backticks mark what the operator types (#871); a string
// argument is a value it interpolates, a name or a host, so its backticks
// are taken out (#959). A bare "%v" or "%s" is the exception: its one
// argument is the whole sentence. An error passes whole too, since it may be
// the hub's own remedy with its marks; outside text in an error is plained
// where it comes in, as the platform and docker errors do.
func roomSentence(format string, args ...any) string {
	if format == "%v" || format == "%s" {
		return fmt.Sprintf(format, args...)
	}
	plain := make([]any, len(args))
	for i, arg := range args {
		if value, ok := arg.(string); ok {
			plain[i] = roomtext.Plain(value)
		} else {
			plain[i] = arg
		}
	}
	return fmt.Sprintf(format, plain...)
}

// storeErr answers a write the store refused. store.ErrNotFound is 404: the
// subject was there when the handler looked it up and gone by the write, and
// a caller who asked to change something that no longer exists broke
// nothing. Anything else is the store failing, 500 (#180).
func (server *Server) storeErr(w http.ResponseWriter, err error, subject string) {
	if errors.Is(err, store.ErrNotFound) {
		server.jsonErr(w, http.StatusNotFound, "%s not found", subject)
		return
	}
	server.jsonErr(w, http.StatusInternalServerError, "%v", err)
}

// jsonErrCode is jsonErr plus a stable machine-readable reason, for the
// cases where one status covers outcomes a client must tell apart. The
// prose stays the human's, the code is the client's.
func (server *Server) jsonErrCode(w http.ResponseWriter, status int, reason, msg string, args ...any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": roomSentence(msg, args...), "code": reason})
}

// Reasons behind an otherwise ambiguous status, sent as "code".
const (
	codeLoopNotRunning = "loop_not_running"
	codeNoWorkstation  = "no_workstation"
	codeBareNotEnabled = "bare_runtime_not_enabled"
	// A docker loop on a hub whose loop listener its workstation cannot
	// reach (#474).
	codeLoopListenerUnreachable = "loop_listener_unreachable"
	// A cloud loop on a hub whose Settings → Cloud is not green (ADR-0056).
	codeCloudNotReady = "cloud_not_ready"
	// gVisor was chosen for a loop on a machine where it isn't registered
	// with docker as the hub asks for it (ADR-0077).
	codeGVisorNotReady = "gvisor_not_ready"
)

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(body)
}

func (server *Server) loopByName(w http.ResponseWriter, r *http.Request) *store.Loop {
	loopRecord, err := server.Store.Loops().GetByName(r.Context(), r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		server.jsonErr(w, http.StatusNotFound, "loop %q not found", r.PathValue("name"))
		return nil
	}
	if err != nil {
		server.jsonErr(w, http.StatusInternalServerError, "%v", err)
		return nil
	}
	return loopRecord
}

// loopView is a loop plus live runtime info for the UI.
type loopView struct {
	*store.Loop
	State string `json:"state"`
	// NextTickAt is the loop's next wake, its own or a fixed one, whichever
	// comes first; 0 for none.
	NextTickAt int64   `json:"next_tick_at"`
	CostToday  float64 `json:"cost_today_usd"`
	// CostDay names the calendar day CostToday sums, as YYYY-MM-DD in the
	// server's own zone. A client that shows the number should not have to
	// work out which day it belongs to, and the boundary is not the one a
	// UTC client would guess.
	CostDay string `json:"cost_day"`
	// CostTodayEstimated is whether CostToday includes a cost the hub
	// estimated, a cloud turn's, and CostTodayUnknownTurns how many of
	// the day's turns it leaves out because their cost is unknown
	// (ADR-0059).
	CostTodayEstimated    bool `json:"cost_today_estimated"`
	CostTodayUnknownTurns int  `json:"cost_today_unknown_turns"`
	// Undelivered counts this loop's messages that never reached their
	// surface and that nobody has dealt with: no successful retry, no
	// dismissal (#269). No age limit — a failure stops counting when
	// someone resolves it, not when a clock decides the operator is done
	// looking. Always present, so a measured zero is distinguishable from a
	// server too old to measure — the lesson of context_fill_pct (#122).
	Undelivered int  `json:"undelivered"`
	HasTGToken  bool `json:"has_tg_token"`
	// HasSlackTokens reports a stored Slack app; the tokens themselves are
	// write-only, like the Telegram token.
	HasSlackTokens bool `json:"has_slack_tokens"`
	// Surface is the platform the loop has an identity on: "telegram",
	// "slack", or "" for none (ADR-0029).
	Surface       string `json:"surface"`
	WorkstationUp bool   `json:"workstation_up"`
	// Rehoming is true from a rehome's 202 until the move lands or fails
	// (#632). It is the actor's, not the row's, so it is false for a loop
	// with no running actor, and after a restart that lost the request.
	Rehoming          bool   `json:"rehoming"`
	WorkstationDetail string `json:"workstation_detail,omitempty"`
	// WorkstationContainment is what a docker loop's workstation runs under
	// now. It differs from Loop.Containment, the one chosen, from a change
	// until the loop's next wake, and is "" while there is no workstation
	// or the hub hasn't looked yet (ADR-0077).
	WorkstationContainment string `json:"workstation_containment"`
	// ContextTokens is the context occupancy the last finished turn of the
	// loop's current session measured at its final API call — what the next
	// prompt would carry into the window. Measured at that turn, not a live
	// gauge — and zero right after a rotation, when a retired session's
	// turns say nothing about the fresh one, or when the last turn predates
	// the measure entirely: 0 means unmeasured, never an empty context.
	ContextTokens int `json:"context_tokens"`
	// ContextLimitTokens is that model's context window, or 0 when we don't
	// know it — an unrecognized or not-yet-run model. Clients show absolute
	// tokens rather than a ratio against a guess.
	ContextLimitTokens int `json:"context_limit_tokens"`
	// ContextFillPct is that occupancy as a percentage of the window — the
	// number rotation is judged by, computed here so the actor, this view
	// and the UI cannot each arrive at their own. 0 when either side of the
	// ratio is unknown: unmeasured, never empty.
	ContextFillPct int `json:"context_fill_pct"`
	// ResolvedModel is the model id the CLI reported for the loop's latest
	// turn — what an alias like "opus" resolved to, or the configured id
	// itself — and "" before any turn has run (#289). The configured model
	// is Loop.Model; a refused one says so in Loop.ModelRefusal.
	ResolvedModel string `json:"resolved_model"`
	// DownReason says why the workstation is not up, empty while it is:
	// powered_off, not_provisioned, unauthenticated, unreachable,
	// hub_unreachable or containment_pending (ADR-0021, ADR-0077).
	DownReason string `json:"down_reason"`
	// CappedUntil is when a capped loop wakes: the latest reset among the
	// plan windows over their thresholds (ADR-0047), the next local day for
	// a loop at its own daily cap (#652), or the reset of a usage limit that
	// refused its turn (#1649), or the slot a lifted loop waits for before
	// its first turn (#1982), whichever is later. 0 for a loop whose state
	// is not capped, even while a cap holds, since a loop in its turn is
	// still busy, and 0 while a usage limit that named no reset holds it,
	// since only the operator lifts that.
	CappedUntil int64 `json:"capped_until"`
	// DailyCapReached is whether the loop's own daily cap holds, so a capped
	// loop's page can say which cap it is under. It is true for a loop in
	// its turn too, which a cap takes at the turn's end.
	DailyCapReached bool `json:"daily_cap_reached"`
	// UsageLimited is whether a usage limit that refused one of the loop's
	// turns holds it, apart from the plan cap, so a capped loop's page can
	// say so (#1657). Its reset is in CappedUntil; one with none named opens
	// the usage_limit problem instead.
	UsageLimited bool `json:"usage_limited,omitempty"`
	// ReleasePending is whether every cap on the loop has lifted and it waits
	// for its slot, spaced from the other loops the lift let go (#1982). Its
	// state is still capped, and its slot is in CappedUntil.
	ReleasePending bool `json:"release_pending,omitempty"`
	// Problems are the open problems the health check found with the loop,
	// oldest first, and Health sums them up for the Fleet row: ok with
	// none, failing while the workstation is down, and otherwise warning
	// (ADR-0053).
	Problems []store.Problem `json:"problems"`
	Health   string          `json:"health"`
	// OwnerDMReady reports that the loop can message its owner privately:
	// an owner is configured and, on Telegram, has opened a chat with this
	// loop's own bot. A bot cannot open one, so until the owner writes
	// there is nowhere to send (#73). A Slack app opens the DM itself.
	OwnerDMReady bool `json:"owner_dm_ready"`
	// OwnerUsername is the name of the account owner_dm reaches on the
	// loop's own surface, when known: the Telegram handle, or the Slack
	// display name. A row's account on another surface names nobody (#1941).
	OwnerUsername string `json:"owner_username,omitempty"`
	// OwnerUser is the name of the user who owns the loop, and "" when it
	// has none or an unclaimed owner, a sender no user is linked as (#731,
	// ADR-0075).
	OwnerUser string `json:"owner_user"`
	// OwnerReachable reports that owner_dm has a person to reach on the
	// loop's surface: the owner user's allowed link there, or an unclaimed
	// owner. OwnerUnreachableWhy says why not: one of the store's
	// OwnerReach values, ownerNone or ownerNoSurface (ADR-0075).
	OwnerReachable      bool   `json:"owner_reachable"`
	OwnerUnreachableWhy string `json:"owner_unreachable_why,omitempty"`
	// OwnerUnclaimed is the account that owns the loop without belonging
	// to any user, while one does (ADR-0075).
	OwnerUnclaimed *unclaimedOwnerView `json:"owner_unclaimed,omitempty"`
	// Connections are the connections attached to the loop, name-sorted,
	// by name and kind only: never a value (ADR-0043).
	Connections []loopConnectionView `json:"connections"`
	// MCPSessionID, MCPServers and ToolCount are what the loop's latest
	// session init in this hub run said it can reach through MCP (#489),
	// all three absent before one. ToolCount counts MCP tools only.
	MCPSessionID string           `json:"mcp_session_id,omitempty"`
	MCPServers   *[]mcpServerView `json:"mcp_servers,omitempty"` // [] for an init with none
	ToolCount    *int             `json:"tool_count,omitempty"`
	// CloudSessionURL is a cloud loop's current session on claude.ai,
	// absent before its first session (ADR-0056).
	CloudSessionURL string `json:"cloud_session_url,omitempty"`
	// CloudTurn is a cloud loop's turn that may be running in a session,
	// absent when the hub knows of none (ADR-0059).
	CloudTurn *CloudTurn `json:"cloud_turn,omitempty"`
	// CloudAllowlistUnconfirmed is set on a cloud loop while the operator
	// hasn't confirmed pasting the current allowlist into the loop's own
	// environment: the hub's egress allowlist doesn't bind the loop, only
	// what its environment allows (ADR-0061).
	CloudAllowlistUnconfirmed bool `json:"cloud_allowlist_unconfirmed,omitempty"`
	// CloudScriptState is a cloud loop's setup script state, as its setup
	// view's script_state says it: current, outdated or unheard (#1748).
	// It is worked out from what the hub records, with no call out. Absent
	// on any other loop.
	CloudScriptState string `json:"cloud_script_state,omitempty"`
	// Langfuse is "unsupported" on a cloud loop, which runs on Anthropic's
	// machines and can't reach the operator's Langfuse, so it exports no
	// traces whatever the settings say (ADR-0064). Absent on any other loop:
	// the Langfuse settings say whether those export.
	Langfuse string `json:"langfuse,omitempty"`
	// EffectiveClaudeLogin is the Claude login the loop runs on, by name,
	// "default" for the hub's default and "" for a bare loop, which runs on
	// this machine's own; ClaudeLoginFrom is where it comes from: loop,
	// team, hub, or host (ADR-0066).
	EffectiveClaudeLogin string `json:"effective_claude_login"`
	ClaudeLoginFrom      string `json:"claude_login_from"`
}

// unclaimedOwnerView names an unclaimed owner by its surface and its
// public name, never by a chat account id alone.
type unclaimedOwnerView struct {
	Surface string `json:"surface"`
	Name    string `json:"name"`
}

// loopConnectionView is one connection a loop holds.
type loopConnectionView struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	// Team is the team the loop holds it through, "" for a connection
	// attached to the loop itself, even one its team holds too (#1610).
	Team string `json:"team,omitempty"`
}

// mcpServerView is one MCP server as the session's init reported it.
type mcpServerView struct {
	Name      string `json:"name"`
	Status    string `json:"status"`
	ToolCount int    `json:"tool_count"`
}

// localDayStart reports the first instant of now's calendar day, in unix
// millis, and the day it names.
//
// "Today" is the operator's day. The previous `Truncate(24 * time.Hour)`
// rounded the instant, which lands on a UTC boundary whatever the machine's
// zone: in Berlin the fleet's spend reset at 01:00 or 02:00 local, so an
// evening session's cost appeared under tomorrow while the operator was still
// reading today. Truncate cannot express a calendar day at all — it knows
// durations, not dates — so the boundary is built from now's own date in now's
// own location. That is also what makes it survive a DST change, where the
// local day is 23 or 25 hours long and no fixed duration is the day.
func localDayStart(now time.Time) (int64, string) {
	start, _ := loop.LocalDay(now)
	return start.UnixMilli(), start.Format("2006-01-02")
}

func (server *Server) view(ctx context.Context, loopRecord *store.Loop) *loopView {
	out := &loopView{Loop: loopRecord, State: loop.StateAsleep, HasTGToken: loopRecord.TGBotToken != "",
		HasSlackTokens: loopRecord.SlackBotToken != "", Surface: loopRecord.Surface(), WorkstationUp: true,
		OwnerDMReady: loopRecord.OwnerDMReady(),
		Connections:  []loopConnectionView{}, Problems: []store.Problem{}, Health: loop.HealthOK}
	login, from := loopRecord.Login()
	out.ClaudeLoginFrom = from
	if from != store.LoginFromHost {
		out.EffectiveClaudeLogin = loginKey(login)
	}
	if connections, err := server.Store.Connections().ListByLoop(ctx, loopRecord.ID); err == nil {
		for _, connection := range connections {
			entry := loopConnectionView{Name: connection.Name, Kind: connection.Kind}
			if !slices.Contains(connection.LoopIDs, loopRecord.ID) {
				entry.Team = loopRecord.Team
			}
			out.Connections = append(out.Connections, entry)
		}
	}
	if loopRecord.Surface() == store.SurfaceTelegram && loopRecord.OwnerTGUserID != 0 {
		if sender, err := server.Store.TGSenders().Get(ctx, loopRecord.OwnerTGUserID); err == nil {
			out.OwnerUsername = sender.Username
		}
	}
	if loopRecord.Surface() == store.SurfaceSlack && loopRecord.OwnerSlackUserID != "" {
		if sender, err := server.Store.SlackSenders().Get(ctx, loopRecord.OwnerSlackUserID); err == nil {
			out.OwnerUsername = defaultStr(sender.Display, sender.Username)
		}
	}
	if loopRecord.OwnerUserID != "" {
		if user, err := server.Store.Users().Get(ctx, loopRecord.OwnerUserID); err == nil {
			out.OwnerUser = user.Name
		}
	}
	out.OwnerReachable, out.OwnerUnreachableWhy = ownerReach(loopRecord)
	if loopRecord.OwnerUnclaimed() {
		out.OwnerUnclaimed = server.unclaimedOwner(ctx, loopRecord)
	}
	if actor, ok := server.Manager.Get(loopRecord.ID); ok {
		out.State = actor.State()
		out.Rehoming = actor.Rehoming()
		health := actor.WorkstationHealth()
		out.WorkstationUp = health.Up
		out.WorkstationDetail = health.Detail
		out.DownReason = actor.DownReason()
		if loopRecord.Runtime == store.RuntimeDocker {
			out.WorkstationContainment = actor.WorkstationContainment()
		}
		if problems := actor.Problems(); len(problems) > 0 {
			out.Problems, out.Health = problems, loop.Health(problems)
		}
		dailyUntil := actor.DailyCapUntil()
		out.DailyCapReached = dailyUntil > 0
		out.UsageLimited = actor.UsageLimited()
		limitUntil := actor.UsageLimitUntil()
		if out.State == loop.StateCapped && (!out.UsageLimited || limitUntil > 0) {
			nowMS := time.Now().UnixMilli()
			// a usage limit that refused a turn holds the loop as a cap does
			out.CappedUntil = max(dailyUntil, limitUntil, actor.ReleaseAt())
			out.ReleasePending = actor.ReleaseAt() > nowMS
			if server.PlanCap != nil {
				if planCap := server.PlanCap.At(effectiveLogin(loopRecord), nowMS); planCap.Holds(nowMS) {
					out.CappedUntil = max(out.CappedUntil, planCap.Until)
				}
			}
		}
		if reach, ok := actor.MCPReach(); ok {
			out.MCPSessionID, out.ToolCount = reach.SessionID, &reach.ToolCount
			servers := []mcpServerView{}
			for _, server := range reach.Servers {
				servers = append(servers, mcpServerView{server.Name, server.Status, server.ToolCount})
			}
			out.MCPServers = &servers
		}
	}
	if latest, err := server.Store.Turns().Latest(ctx, loopRecord.ID); err == nil {
		// what the configured model resolved to, whichever session ran it:
		// an alias names a family, and this is the release it meant then
		out.ResolvedModel = latest.Model
		if latest.SessionID == loopRecord.CurrentSessionID {
			out.ContextTokens = latest.ContextTokens
			out.ContextLimitTokens = loop.ContextLimit(latest.Model)
			out.ContextFillPct = loop.FillPercent(out.ContextTokens, out.ContextLimitTokens)
		}
	}
	if entry, err := server.Store.Schedule().Get(ctx, loopRecord.ID); err == nil {
		out.NextTickAt = entry.NextWakeAt()
	}
	dayStart, day := localDayStart(time.Now())
	out.CostDay = day
	if spend, err := server.Store.Turns().CostSince(ctx, loopRecord.ID, dayStart); err == nil {
		out.CostToday, out.CostTodayEstimated, out.CostTodayUnknownTurns = spend.USD, spend.Estimated, spend.UnknownTurns
	}
	if loopRecord.Runtime == store.RuntimeCloud && server.CloudSessions != nil {
		out.CloudSessionURL = server.CloudSessions.SessionURL(loopRecord.ID)
		out.CloudTurn = server.CloudSessions.Turn(loopRecord.ID)
	}
	if loopRecord.Runtime == store.RuntimeCloud {
		out.CloudAllowlistUnconfirmed = server.cloudLoopAllowlistUnconfirmed(ctx, loopRecord)
		if state, err := server.cloudLoopScriptState(ctx, loopRecord); err == nil {
			out.CloudScriptState = state
		} else {
			server.Log.Warn("cloud loop's setup script state", "loop", loopRecord.Name, "err", err)
		}
		out.Langfuse = langfuseUnsupported
	}
	if failures, err := server.Store.Messages().UnresolvedSendFailures(ctx, loopRecord.ID); err == nil {
		out.Undelivered = failures
	} else {
		// The zero this leaves behind is the one thing this field must not
		// say quietly, so it is said loudly somewhere.
		server.Log.Error("undelivered count", "loop", loopRecord.Name, "err", err)
	}
	return out
}

// --- handlers ---

// handleVersion names the build. Unauthenticated like health: everything
// here is already in the binary anyone asking can run, and an operator
// filing a bug should not have to find a token to say which Rulo it was.
func (server *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, server.Build)
}

func (server *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	// Liveness and nothing else: this answers anyone who can reach the port.
	// Facts about the host (its default runtime, its claude CLI) are the
	// operator's, and live in settings (#258).
	writeJSON(w, 200, map[string]any{"ok": true})
}

// loopChanged tells every surface a loop's configuration changed. Every one,
// not the loop's own: a detach from one surface and an attach to another are
// both changes, and whether an edit concerns a surface is the surface's call
// (ADR-0029).
func (server *Server) loopChanged(ctx context.Context, loopID string) {
	for _, loopSurface := range server.Surfaces {
		loopSurface.LoopChanged(ctx, loopID)
	}
}

// defaultRuntime is the kind a loop is created as when its request names
// none: the one the hub was started with, bare when it was given none.
func (server *Server) defaultRuntime() string {
	return defaultStr(server.DefaultRuntime, store.RuntimeBare)
}

func (server *Server) handleListLoops(w http.ResponseWriter, r *http.Request) {
	loops, err := server.Store.Loops().List(r.Context())
	if err != nil {
		server.jsonErr(w, 500, "%v", err)
		return
	}
	views := make([]*loopView, 0, len(loops))
	for _, loopRecord := range loops {
		views = append(views, server.view(r.Context(), loopRecord))
	}
	writeJSON(w, 200, views)
}

type createLoopReq struct {
	Name            string  `json:"name"`
	Mission         string  `json:"mission"`
	Model           string  `json:"model"`
	Effort          string  `json:"effort"`         // ""|low|medium|high|xhigh|max
	Pacing          string  `json:"pacing"`         // ""(=fixed)|fixed|self
	Subagents       string  `json:"subagents"`      // ""(=allowed)|allowed|off
	DailyCapUSD     float64 `json:"daily_cap_usd"`  // 0 = no cap
	ClaudeLogin     string  `json:"claude_login"`   // docker only; ""(=the default) or a Claude login's name (ADR-0060)
	Runtime         string  `json:"runtime"`        // ""(=server default)|bare|docker|cloud; set at creation; a bare loop moves to docker only through POST .../rehome (ADR-0018)
	Image           string  `json:"image"`          // docker only; "" = the server's default image
	MemMB           int     `json:"mem_mb"`         // docker only; 0 = 4096 (ADR-0017)
	CPUs            float64 `json:"cpus"`           // docker only; 0 = 2
	Containment     string  `json:"containment"`    // docker only; ""(=standard)|standard|gvisor (ADR-0077)
	WorkspacePath   string  `json:"workspace_path"` // bare only; empty = no workspace
	WorkspaceMode   string  `json:"workspace_mode"` // "auto" (default) | "dir" | "none"
	TickIntervalSec int     `json:"tick_interval_sec"`
	MinWakeSec      int     `json:"min_wake_sec"`
	MaxWakeSec      int     `json:"max_wake_sec"`
	IdleTimeoutSec  int     `json:"idle_timeout_sec"`
	TGBotToken      string  `json:"tg_bot_token"`
	// SlackAppToken and SlackBotToken give the new loop a Slack app instead
	// of a Telegram bot; both or neither.
	SlackAppToken string `json:"slack_app_token"`
	SlackBotToken string `json:"slack_bot_token"`
	// Team puts the new loop in a team; absent or "", it is in none
	// (ADR-0066).
	Team string `json:"team"`
	// Owner names the user who owns the new loop; absent or "", newLoopOwner
	// picks one (ADR-0075).
	Owner string `json:"owner"`
	// Skills are the skills of an imported bot the operator ticked, as its
	// draft carried them, installed in the loop's workdir with no fetch
	// (#1364).
	Skills []promptschat.Skill `json:"skills"`
	// cloud only: the repos and environment its sessions start from
	// (ADR-0061)
	cloudSetupReq
}

var validEfforts = map[string]bool{"": true, "low": true, "medium": true, "high": true, "xhigh": true, "max": true}

func validPacing(pacing string) bool {
	return pacing == "" || pacing == store.PacingFixed || pacing == store.PacingSelf
}

// validSubagents reports whether subagents is a loop's setting, or empty
// for the default.
func validSubagents(subagents string) bool {
	return subagents == "" || subagents == store.SubagentsAllowed || subagents == store.SubagentsOff
}

// subagentsRefusal says why a loop on loopRuntime cannot have subagents
// set as asked, or "" when it can. A cloud loop's claude runs on Anthropic's machine,
// started by a command line that carries no tool list, so the hub could
// store "off" and not enforce it (#855).
func subagentsRefusal(subagents, loopRuntime string) string {
	if subagents == store.SubagentsOff && loopRuntime == store.RuntimeCloud {
		return "subagents can't be turned off on a cloud loop: the hub starts its session with no say over its tools"
	}
	return ""
}

// containmentRefusal says why a loop on loopRuntime can't have containment,
// or nil when it can. gVisor is refused on a machine that can't run it, with
// what to do about it, so no loop is left that can't wake (ADR-0077).
func (server *Server) containmentRefusal(ctx context.Context, containment, loopRuntime string) *requestError {
	switch {
	case containment != store.ContainmentStandard && containment != store.ContainmentGVisor:
		return refusalf(400, "", "containment must be 'standard' or 'gvisor'")
	case loopRuntime != store.RuntimeDocker:
		return refusalf(400, "", "containment applies to docker loops only")
	case containment == store.ContainmentStandard:
		return nil
	case server.GVisorReady == nil:
		return refusalf(409, codeGVisorNotReady, "this hub can't check for gVisor")
	}
	if err := server.GVisorReady(ctx); err != nil {
		return refusalf(409, codeGVisorNotReady, "%v", err)
	}
	return nil
}

// maxDailyCapUSD bounds a loop's daily cap: past it a cap is a typo, not
// a limit anyone means.
const maxDailyCapUSD = 100000

// dailyCapRefusal says why capUSD can't be a loop's daily cap, or "" when
// it can (#652).
func dailyCapRefusal(capUSD float64) string {
	if capUSD < 0 || capUSD > maxDailyCapUSD {
		return fmt.Sprintf("daily_cap_usd must be between 0 (no cap) and %d", maxDailyCapUSD)
	}
	return ""
}

func (server *Server) handleCreateLoop(w http.ResponseWriter, r *http.Request) {
	var req createLoopReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		server.jsonErr(w, 400, "bad json: %v", err)
		return
	}
	loopRecord, refusal := server.prepareLoop(r.Context(), &req)
	if refusal != nil {
		server.refuse(w, refusal)
		return
	}
	if err := server.stageSkills(loopRecord, req.Skills); err != nil {
		server.jsonErr(w, 500, "skills not staged: %v", err)
		return
	}
	if refusal := server.storeLoop(r.Context(), loopRecord); refusal != nil {
		server.unstageSkills(loopRecord)
		server.refuse(w, refusal)
		return
	}
	// A new loop is minted with a hub MCP token, and may arrive with a bot
	// token or a Slack app's pair: secret values that did not exist a
	// moment ago.
	server.secretsChanged(r.Context())
	server.startLoop(r, loopRecord)
	writeJSON(w, 201, server.view(r.Context(), loopRecord))
}

// prepareLoop checks what req asks for and builds the loop, which is not
// stored yet. A refusal says why the loop can't be made as asked.
func (server *Server) prepareLoop(ctx context.Context, req *createLoopReq) (*store.Loop, *requestError) {
	req.Name = strings.ToLower(strings.TrimSpace(req.Name))
	if !nameRe.MatchString(req.Name) {
		return nil, refusalf(400, "", "name must match %s", nameRe.String())
	}
	if req.Name == route.BroadcastToken {
		// @all addresses the group's eligible loops; a loop of that name
		// could never be mentioned, only broadcast to (#74).
		return nil, refusalf(400, "", "%q is reserved: @%s addresses every eligible loop in the group",
			route.BroadcastToken, route.BroadcastToken)
	}
	if strings.TrimSpace(req.Mission) == "" {
		return nil, refusalf(400, "", "mission is required")
	}
	if !validEfforts[req.Effort] {
		return nil, refusalf(400, "", "effort must be one of: low, medium, high, xhigh, max (or empty for default)")
	}
	// Trimmed as the model list trims what it is given.
	req.Model = strings.TrimSpace(req.Model)
	if err := loop.ValidLoopModel(req.Model); err != nil {
		return nil, refusalf(400, "", "%v", err)
	}
	if !validPacing(req.Pacing) {
		return nil, refusalf(400, "", "pacing must be 'fixed' or 'self'")
	}
	if !validSubagents(req.Subagents) {
		return nil, refusalf(400, "", "subagents must be 'allowed' or 'off'")
	}

	loopRuntime := defaultStr(req.Runtime, server.defaultRuntime())
	switch loopRuntime {
	case store.RuntimeBare:
		if !server.BareAllowed {
			return nil, refusalf(400, codeBareNotEnabled,
				"a bare loop runs uncontained on this machine; start %s with `--allow-bare` (or `--runtime bare`) to allow one", server.Build.Command())
		}
		if req.Image != "" || req.MemMB != 0 || req.CPUs != 0 {
			return nil, refusalf(400, "", "image, mem_mb and cpus apply to docker loops only")
		}
	case store.RuntimeDocker:
		if req.WorkspacePath != "" {
			return nil, refusalf(400, "", "a docker loop's workstation is its workspace; workspace_path applies to bare loops only")
		}
		if req.MemMB != 0 && (req.MemMB < 256 || req.MemMB > 262144) {
			return nil, refusalf(400, "", "mem_mb must be between 256 and 262144")
		}
		if req.CPUs != 0 && (req.CPUs < 0.1 || req.CPUs > 64) {
			return nil, refusalf(400, "", "cpus must be between 0.1 and 64")
		}
		if server.RuntimeAvailable != nil {
			if err := server.RuntimeAvailable(ctx, store.RuntimeDocker); err != nil {
				return nil, refusalf(400, "", "docker runtime unavailable: %v", err)
			}
		}
		if server.LoopListenerReachable != nil {
			if err := server.LoopListenerReachable(ctx); err != nil {
				return nil, refusalf(400, codeLoopListenerUnreachable, "%v", err)
			}
		}
	case store.RuntimeCloud:
		if req.Image != "" || req.MemMB != 0 || req.CPUs != 0 || req.WorkspacePath != "" {
			return nil, refusalf(400, "", "a cloud loop runs on Anthropic's machine; image, mem_mb, cpus and workspace_path don't apply")
		}
		if err := server.cloudReady(ctx); err != nil {
			return nil, refusalf(409, codeCloudNotReady, "%v", err)
		}
	default:
		return nil, refusalf(400, "", "runtime must be 'bare', 'docker' or 'cloud' (or empty for the server default)")
	}
	if refusal := subagentsRefusal(req.Subagents, loopRuntime); refusal != "" {
		return nil, refusalf(400, "", "%s", refusal)
	}
	if req.Containment != "" {
		if refusal := server.containmentRefusal(ctx, req.Containment, loopRuntime); refusal != nil {
			return nil, refusal
		}
	}
	if refusal := dailyCapRefusal(req.DailyCapUSD); refusal != "" {
		return nil, refusalf(400, "", "%s", refusal)
	}
	claudeLogin := loopLoginName(req.ClaudeLogin)
	if refusal := loopLoginRefusal(claudeLogin, loopRuntime); refusal != nil {
		return nil, refusal
	}
	var cloudSetup store.CloudSetup
	if req.given() {
		if loopRuntime != store.RuntimeCloud {
			return nil, refusalf(400, "", "cloud_repo, cloud_branch, cloud_repos and cloud_environment_id apply to cloud loops only")
		}
		setup, refusal := server.cloudSetup(ctx, claudeLogin, false, store.CloudSetup{}, req.cloudSetupReq)
		if refusal != nil {
			return nil, refusal
		}
		cloudSetup = setup
	}
	names, err := server.namesInUse(ctx)
	if err != nil {
		return nil, refusalf(500, "", "%v", err)
	}
	if refusal := names.nameRefusal(req.Name); refusal != nil {
		return nil, refusal
	}

	nowMS := time.Now().UnixMilli()
	loopRecord := &store.Loop{
		ID:                 loopID(),
		Name:               req.Name,
		Mission:            req.Mission,
		Model:              req.Model,
		Effort:             req.Effort,
		Pacing:             defaultStr(req.Pacing, store.PacingFixed),
		FixedWakes:         []store.FixedWake{},
		Subagents:          defaultStr(req.Subagents, store.SubagentsAllowed),
		DailyCapUSD:        req.DailyCapUSD,
		ClaudeLogin:        claudeLogin,
		CloudRepo:          cloudSetup.Repo,
		CloudBranch:        cloudSetup.Branch,
		CloudRepos:         cloudSetup.Repos,
		CloudEnvironmentID: cloudSetup.EnvironmentID,
		TickIntervalSec:    defaultInt(req.TickIntervalSec, 1800),
		MinWakeSec:         defaultInt(req.MinWakeSec, 300),
		MaxWakeSec:         defaultInt(req.MaxWakeSec, 14400),
		IdleTimeoutSec:     defaultInt(req.IdleTimeoutSec, 90),
		TGBotToken:         strings.TrimSpace(req.TGBotToken),
		Runtime:            loopRuntime,
		Status:             store.StatusActive,
		CreatedAt:          nowMS,
		UpdatedAt:          nowMS,
	}
	if loopRuntime == store.RuntimeDocker {
		loopRecord.Image = strings.TrimSpace(req.Image)
		loopRecord.MemMB = defaultInt(req.MemMB, 4096)
		loopRecord.CPUs = req.CPUs
		if loopRecord.CPUs == 0 {
			loopRecord.CPUs = 2
		}
		loopRecord.Containment = defaultStr(req.Containment, store.ContainmentStandard)
	}

	if telegram := server.Surfaces[store.SurfaceTelegram]; loopRecord.TGBotToken != "" && telegram != nil {
		identity, err := telegram.ValidateCredential(ctx, surface.Credential{Token: loopRecord.TGBotToken})
		if err != nil {
			return nil, refusalf(400, "", "telegram token rejected: %v", err)
		}
		if refusal := names.botRefusal(identity.Name, loopRecord.ID); refusal != nil {
			return nil, refusal
		}
		loopRecord.TGBotUsername = identity.Name
	}
	if strings.TrimSpace(req.SlackAppToken) != "" || strings.TrimSpace(req.SlackBotToken) != "" {
		if loopRecord.TGBotToken != "" {
			return nil, oneSurface("")
		}
		identity, refusal := server.slackIdentity(ctx, loopRecord.ID, req.SlackAppToken, req.SlackBotToken)
		if refusal != nil {
			return nil, refusal
		}
		loopRecord.SlackAppToken, loopRecord.SlackBotToken = identity.AppToken, identity.BotToken
		loopRecord.SlackBotUserID, loopRecord.SlackBotName = identity.BotUserID, identity.BotName
		loopRecord.SlackTeamID, loopRecord.SlackTeamName = identity.TeamID, identity.TeamName
	}

	if refusal := checkSkillRules(loopRecord, req.Skills); refusal != nil {
		return nil, refusal
	}
	if loopRecord.Runtime == store.RuntimeDocker {
		// The workstation is the workspace (ADR-0017): claude's cwd is the
		// volume-backed home inside the container, stable across wakes.
		loopRecord.WorkspaceMode = store.WorkspaceNone
		loopRecord.WorkspacePath = runtime.WorkstationHome
	} else if err := server.resolveWorkspace(loopRecord, req.WorkspacePath, req.WorkspaceMode); err != nil {
		return nil, refusalf(400, "", "%v", err)
	}
	if refusal := checkSkillPlace(loopRecord, req.Skills); refusal != nil {
		if loopRecord.WorkspaceMode == store.WorkspaceWorktree {
			// made for this loop a moment ago, and the loop won't exist
			if err := gitws.Remove(loopRecord.RepoPath, loopRecord.WorktreePath); err != nil {
				server.Log.Warn("a refused create's worktree was not removed", "worktree", loopRecord.WorktreePath, "err", err)
			}
		}
		return nil, refusal
	}

	owner, refusal := server.newLoopOwner(ctx, strings.TrimSpace(req.Owner))
	if refusal != nil {
		return nil, refusal
	}
	loopRecord.OwnerUserID = owner.ID

	if refusal := server.loopTeamRefusal(ctx, req.Team); refusal != nil {
		return nil, refusal
	}
	loopRecord.Team = req.Team

	return loopRecord, nil
}

// storeLoop stores a loop prepareLoop built, under its Claude login. A
// loop made into a team is checked against the team's connections here,
// under attachMu to the create, so no team attach lands in between.
func (server *Server) storeLoop(ctx context.Context, loopRecord *store.Loop) *requestError {
	server.attachMu.Lock()
	defer server.attachMu.Unlock()
	if refusal := server.teamConnectionsRefusal(ctx, loopRecord.Team, loopRecord); refusal != nil {
		return refusal
	}
	refusal, err := server.putOnLogin(ctx, loopRecord.ClaudeLogin, func() error {
		return server.Store.Loops().Create(ctx, loopRecord)
	})
	if onSurface := server.loopNotOnSurface(ctx, err); onSurface != nil && refusal == nil {
		return onSurface
	}
	switch {
	case refusal != nil:
		return refusal
	case errors.Is(err, store.ErrDuplicate):
		return refusalf(409, "", "a loop named %q already exists", loopRecord.Name)
	case err != nil:
		return refusalf(500, "", "%v", err)
	}
	if loopRecord.Team != "" {
		server.teamEgressChanged(ctx)
	}
	return nil
}

// startLoop hands a stored loop to the manager and schedules its first
// tick shortly, so the mission starts without waiting a full interval,
// and records its creation. The caller tells the redactor of its secrets
// first.
func (server *Server) startLoop(r *http.Request, loopRecord *store.Loop) {
	server.Manager.Add(loopRecord)
	server.loopChanged(r.Context(), loopRecord.ID)
	server.Sched.ScheduleNow(loopRecord.ID)
	server.recordChange(r, store.LoopChangeCreate, loopRecord)
}

// resolveWorkspace decides the loop's cwd. Every loop needs a stable cwd
// (claude sessions are keyed by it); workspace-less loops get a home dir
// under the data dir.
func (server *Server) resolveWorkspace(loopRecord *store.Loop, path, mode string) error {
	path = strings.TrimSpace(path)
	if path == "" || mode == "none" {
		home := filepath.Join(server.DataDir, "homes", loopRecord.Name)
		if err := os.MkdirAll(home, 0o755); err != nil {
			return err
		}
		loopRecord.WorkspaceMode = store.WorkspaceNone
		loopRecord.WorkspacePath = home
		return nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("workspace path %s is not a directory", abs)
	}
	if mode != "dir" && gitws.IsGitRepo(abs) {
		wt := filepath.Join(server.DataDir, "worktrees", loopRecord.Name)
		branch, err := gitws.Create(abs, wt, loopRecord.Name)
		if err != nil {
			return err
		}
		loopRecord.WorkspaceMode = store.WorkspaceWorktree
		loopRecord.RepoPath = abs
		loopRecord.WorktreePath = wt
		loopRecord.WorkspacePath = wt
		loopRecord.Branch = branch
		return nil
	}
	loopRecord.WorkspaceMode = store.WorkspaceDir
	loopRecord.WorkspacePath = abs
	return nil
}

func (server *Server) handleGetLoop(w http.ResponseWriter, r *http.Request) {
	loopRecord := server.loopByName(w, r)
	if loopRecord == nil {
		return
	}
	writeJSON(w, 200, server.view(r.Context(), loopRecord))
}

// What a PATCH did about the loop's session, reported alongside the loop it
// saved. A mission is part of the loop's system prompt, and a running session
// cannot be given a new one (#162): the change is announced to the session it
// finds — the standing-instructions note carries it at the next wake — but
// the prompt itself is only replaced when the loop starts a fresh session.
// #261 settled that saving asks for that rotation rather than waiting for one
// to come along, which may be hours.
//
// The API asks for it rather than leaving it to a client: only the API knows
// whether the mission it was handed is a change, and a client that rotated
// unconditionally would charge an operator their loop's whole context for
// pressing Save on text nobody touched.
//
// Always present, so a client can tell a server that did not rotate from one
// too old to — the lesson of context_fill_pct (#122).
const (
	// The mission was not named, or is what it already was. Nothing was asked.
	rotationNone = "none"
	// A rotation was asked for. It fires at the loop's next quiet boundary
	// (ADR-0022): the loop finishes the turn it is in, writes its handoff
	// note, and continues on a fresh session under the new mission. Queued,
	// never "in force now".
	rotationQueued = "queued"
	// The mission changed and saved, but there is no session to rotate: the
	// loop has no running actor, or has one that has not started a session.
	// Not an error — there is no prompt in force to be stale, and the new
	// mission is the one the loop's next session is built from.
	rotationNoSession = "no_session"
)

// missionChanged reports whether an edit asks for a different mission.
// Compared trimmed: trailing whitespace is what a textarea collects, not
// something an operator means to spend a session's context on.
func missionChanged(before, after string) bool {
	return strings.TrimSpace(before) != strings.TrimSpace(after)
}

type patchLoopReq struct {
	Mission         *string  `json:"mission"`
	Model           *string  `json:"model"`
	Effort          *string  `json:"effort"`
	Pacing          *string  `json:"pacing"`
	Subagents       *string  `json:"subagents"`
	DailyCapUSD     *float64 `json:"daily_cap_usd"`
	ClaudeLogin     *string  `json:"claude_login"`
	Containment     *string  `json:"containment"` // docker only
	TickIntervalSec *int     `json:"tick_interval_sec"`
	MinWakeSec      *int     `json:"min_wake_sec"`
	MaxWakeSec      *int     `json:"max_wake_sec"`
	IdleTimeoutSec  *int     `json:"idle_timeout_sec"`
	// FixedWakes is the whole list, [] for none (#1898).
	FixedWakes *[]fixedWakeReq `json:"fixed_wakes"`
	TGBotToken *string         `json:"tg_bot_token"`
	// SlackAppToken and SlackBotToken attach, rotate or (both "") detach the
	// loop's Slack app. Both or neither.
	SlackAppToken *string `json:"slack_app_token"`
	SlackBotToken *string `json:"slack_bot_token"`
	// Team moves the loop into a team, or out of every team with "".
	Team *string `json:"team"`
	// cloud only, while the loop is paused (ADR-0061)
	cloudSetupReq
}

// patchLoopResp is the saved loop with one field the loop itself does not
// have: what the save did about its session. Embedded rather than wrapped, so
// every field a client already reads from a PATCH is where it was.
type patchLoopResp struct {
	*loopView
	Rotation string `json:"rotation"`
}

func (server *Server) handlePatchLoop(w http.ResponseWriter, r *http.Request) {
	loopRecord := server.loopByName(w, r)
	if loopRecord == nil {
		return
	}
	var req patchLoopReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		server.jsonErr(w, 400, "bad json: %v", err)
		return
	}
	if req.Mission != nil && strings.TrimSpace(*req.Mission) == "" {
		// The same refusal the create path gives (:396 before this block).
		// A loop whose instructions are the empty string has no useful
		// reading, and the column would take one: it is NOT NULL DEFAULT ''.
		server.jsonErr(w, 400, "mission is required")
		return
	}
	if req.Model != nil {
		model := strings.TrimSpace(*req.Model)
		req.Model = &model
		if err := loop.ValidLoopModel(model); err != nil {
			server.jsonErr(w, 400, "%v", err)
			return
		}
	}
	// Built as an edit rather than applied to loopRecord: the loop was read before
	// the token round-trip below, and writing that copy back reverts
	// whatever the Telegram poller learned meanwhile (#164).
	edit := store.LoopEdit{
		Mission:         req.Mission,
		Model:           req.Model,
		TickIntervalSec: req.TickIntervalSec,
		MinWakeSec:      req.MinWakeSec,
		MaxWakeSec:      req.MaxWakeSec,
		IdleTimeoutSec:  req.IdleTimeoutSec,
		UpdatedAt:       time.Now().UnixMilli(),
	}
	if req.Effort != nil {
		if !validEfforts[*req.Effort] {
			server.jsonErr(w, 400, "effort must be one of: low, medium, high, xhigh, max (or empty for default)")
			return
		}
		edit.Effort = req.Effort
	}
	if req.Pacing != nil {
		if !validPacing(*req.Pacing) {
			server.jsonErr(w, 400, "pacing must be 'fixed' or 'self'")
			return
		}
		pacing := defaultStr(*req.Pacing, store.PacingFixed)
		edit.Pacing = &pacing
	}
	if req.FixedWakes != nil {
		fixedWakes, refusal := fixedWakesOf(*req.FixedWakes)
		if refusal != "" {
			server.jsonErr(w, 400, "%s", refusal)
			return
		}
		edit.FixedWakes = &fixedWakes
	}
	if req.Subagents != nil {
		if !validSubagents(*req.Subagents) {
			server.jsonErr(w, 400, "subagents must be 'allowed' or 'off'")
			return
		}
		subagents := defaultStr(*req.Subagents, store.SubagentsAllowed)
		if refusal := subagentsRefusal(subagents, loopRecord.Runtime); refusal != "" {
			server.jsonErr(w, 400, "%s", refusal)
			return
		}
		edit.Subagents = &subagents
	}
	if req.DailyCapUSD != nil {
		if refusal := dailyCapRefusal(*req.DailyCapUSD); refusal != "" {
			server.jsonErr(w, 400, "%s", refusal)
			return
		}
		edit.DailyCapUSD = req.DailyCapUSD
	}
	// one the loop already has is no choice, so a client that sends every
	// setting back can still edit a loop whose gVisor is gone
	if req.Containment != nil && *req.Containment != loopRecord.Containment {
		if refusal := server.containmentRefusal(r.Context(), *req.Containment, loopRecord.Runtime); refusal != nil {
			server.refuse(w, refusal)
			return
		}
		edit.Containment = req.Containment
	}
	putOn := ""
	if req.ClaudeLogin != nil {
		putOn = loopLoginName(*req.ClaudeLogin)
		if refusal := loopLoginRefusal(putOn, loopRecord.Runtime); refusal != nil {
			server.refuse(w, refusal)
			return
		}
		edit.ClaudeLogin = &putOn
	}
	if req.Team != nil {
		if refusal := server.loopTeamRefusal(r.Context(), *req.Team); refusal != nil {
			server.refuse(w, refusal)
			return
		}
		// held to the edit, so no attach lands between the check and the move
		server.attachMu.Lock()
		defer server.attachMu.Unlock()
		if *req.Team != loopRecord.Team {
			if refusal := server.teamConnectionsRefusal(r.Context(), *req.Team, loopRecord); refusal != nil {
				server.refuse(w, refusal)
				return
			}
		}
		edit.Team = req.Team
	}
	if req.given() && loopRecord.Runtime != store.RuntimeCloud {
		server.jsonErr(w, 400, "cloud_repo, cloud_branch, cloud_repos and cloud_environment_id apply to cloud loops only")
		return
	}
	// A cloud loop's session runs under its login's account, in an
	// environment of that account, so a move to another login is a change
	// of where it starts, as a repo or environment change is (#1078).
	moved := loopRecord.Runtime == store.RuntimeCloud && req.ClaudeLogin != nil && putOn != loopRecord.ClaudeLogin
	if req.given() || moved {
		if loopRecord.Status != store.StatusPaused {
			server.jsonErrCode(w, 409, codeCloudLoopRunning, "a cloud loop's repos, environment and Claude login change only while it is paused: its sessions start from them")
			return
		}
		login := loopRecord.ClaudeLogin
		if req.ClaudeLogin != nil {
			login = putOn
		}
		setup, refusal := server.cloudSetup(r.Context(), login, moved, store.CloudSetupOf(loopRecord), req.cloudSetupReq)
		if refusal != nil {
			server.refuse(w, refusal)
			return
		}
		if req.given() {
			edit.Cloud = &setup
		}
		// The hub token is the old account's environment secret, which
		// that account keeps after the move, so the move revokes it as a
		// kill does; the loop waits for Rotate token to mint one for the
		// new environment (#1078).
		edit.RevokeHubToken = moved
	}
	if refusal := server.surfaceEdit(r.Context(), loopRecord, req.TGBotToken, req.SlackAppToken, req.SlackBotToken, &edit); refusal != nil {
		server.refuse(w, refusal)
		return
	}
	var updated *store.Loop
	refusal, err := server.putOnLogin(r.Context(), putOn, func() (err error) {
		updated, err = server.Store.Loops().Edit(r.Context(), loopRecord.ID, edit)
		return err
	})
	if refusal != nil {
		server.refuse(w, refusal)
		return
	}
	if onSurface := server.loopNotOnSurface(r.Context(), err); onSurface != nil {
		server.refuse(w, onSurface)
		return
	}
	if err != nil {
		server.storeErr(w, err, "loop")
		return
	}
	if req.TGBotToken != nil || req.SlackAppToken != nil || req.SlackBotToken != nil {
		server.secretsChanged(r.Context())
	}
	// leaving a team unbinds the loop's rooms in the team's channels
	if updated.Team != loopRecord.Team {
		server.roomsChanged(r, updated.ID)
		server.teamConnectionsChanged(r.Context(), updated.ID, loopRecord.Team, updated.Team)
		server.teamEgressChanged(r.Context())
	}
	// The stored row, not the edited copy: everything this request did not
	// name reaches the actor and the surface as it actually stands.
	server.Manager.UpdateLoop(updated)
	server.loopChanged(r.Context(), updated.ID)
	if edit.FixedWakes != nil {
		server.Sched.FixedWakesChanged(updated.ID)
	}
	// The proxy picks the token at each request, and a move also closes the
	// process at its next quiet boundary, as an env-var change does, so the
	// session goes on in a process that has only known the new login
	// (ADR-0060). Joining or leaving a team with a login of its own is a move
	// too, for a loop that names none (ADR-0066).
	if effectiveLogin(updated) != effectiveLogin(loopRecord) {
		if actor, ok := server.Manager.Get(updated.ID); ok {
			actor.RefreshEnv()
			if edit.RevokeHubToken {
				actor.TokenChanged()
			}
		}
	}
	// After UpdateLoop, so the session the rotation starts is built from the
	// mission this request saved rather than the one it replaced. `loopRecord`
	// is the row as it was read at the top of the handler, which is what makes
	// this a comparison and not a tautology.
	rotation := rotationNone
	if req.Mission != nil && missionChanged(loopRecord.Mission, *req.Mission) {
		rotation = rotationNoSession
		if actor, ok := server.Manager.Get(updated.ID); ok {
			// An error here means there is no session to rotate, which is
			// not a failed save: handleRotate answers 409 for it because an
			// operator asking for a rotation outright gets nothing, while
			// here the mission is stored and the loop's next session carries
			// it. Reported, not raised.
			if err := actor.Rotate(store.RotationReasonMission); err == nil {
				rotation = rotationQueued
			}
		}
	}
	writeJSON(w, 200, patchLoopResp{loopView: server.view(r.Context(), updated), Rotation: rotation})
}

func (server *Server) handleDeleteLoop(w http.ResponseWriter, r *http.Request) {
	loopRecord := server.loopByName(w, r)
	if loopRecord == nil {
		return
	}
	server.Manager.Remove(loopRecord.ID)
	for _, loopSurface := range server.Surfaces {
		loopSurface.LoopRemoved(loopRecord.ID)
	}
	if r.URL.Query().Get("remove_worktree") == "1" && loopRecord.WorkspaceMode == store.WorkspaceWorktree {
		if err := gitws.Remove(loopRecord.RepoPath, loopRecord.WorktreePath); err != nil {
			server.Log.Warn("worktree remove", "err", err)
		}
	}
	_ = server.Store.Sessions().End(r.Context(), loopRecord.CurrentSessionID, store.EndReasonKilled, time.Now().UnixMilli())
	if err := server.Store.Loops().Delete(r.Context(), loopRecord.ID, time.Now().UnixMilli()); err != nil {
		server.jsonErr(w, 500, "%v", err)
		return
	}
	server.secretsChanged(r.Context()) // the connections only it held went with it
	if loopRecord.Team != "" {
		server.teamEgressChanged(r.Context()) // so teams_applied_at compares lists without it
	}
	// The workstation goes last: the loop's hub token went with its
	// record, so a cloud loop's archive calls, up to a minute, or a
	// failed one, leave no token that works (ADR-0056).
	server.Manager.DestroyWorkstation(loopRecord.ID, loopRecord.Runtime)
	writeJSON(w, 200, map[string]bool{"deleted": true})
}

func (server *Server) handlePause(w http.ResponseWriter, r *http.Request) {
	loopRecord := server.loopByName(w, r)
	if loopRecord == nil {
		return
	}
	if _, stored := server.pauseLoop(r.Context(), loopRecord, authorOf(r, "")); stored != nil && loopRecord.Runtime == store.RuntimeCloud {
		server.jsonErr(w, http.StatusInternalServerError, "the loop is paused, but its pause was not stored, so its cloud session can still reach the hub; pausing it again retries: %v", stored)
		return
	}
	writeJSON(w, 200, server.view(r.Context(), loopRecord))
}

// pauseLoop stops the loop: its status, then its actor and its schedule.
// by is who paused it, the record's actor, and it reports whether this
// call paused it: a loop already paused keeps the pauser it has
// (ADR-0067). The error is the status's write, which the rest goes on
// without. A cloud loop's token is refused by that status (ADR-0061), so
// a write that failed leaves its session able to reach the hub.
func (server *Server) pauseLoop(ctx context.Context, loopRecord *store.Loop, by string) (bool, error) {
	at := time.Now().UnixMilli()
	paused, stored := server.Store.Loops().Pause(ctx, loopRecord.ID, by, at)
	switch {
	case paused:
		loopRecord.PausedBy, loopRecord.UpdatedAt = by, at
	case stored == nil:
		// already paused, maybe since loopRecord was read: its pauser stands
		if fresh, err := server.Store.Loops().Get(ctx, loopRecord.ID); err == nil {
			loopRecord.PausedBy, loopRecord.UpdatedAt = fresh.PausedBy, fresh.UpdatedAt
		}
	}
	loopRecord.Status = store.StatusPaused
	if actor, ok := server.Manager.Get(loopRecord.ID); ok {
		_ = actor.Pause()
	}
	server.Sched.Suspend(loopRecord.ID)
	return paused, stored
}

// handlePower runs one of the operator's power controls on a loop's
// workstation and answers with the loop as it stands afterwards — the call
// is synchronous, so the control room can render the result rather than
// wait for the stream to correct it (ADR-0021).
func (server *Server) handlePower(verb string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		loopRecord := server.loopByName(w, r)
		if loopRecord == nil {
			return
		}
		actor, ok := server.Manager.Get(loopRecord.ID)
		if !ok {
			server.jsonErrCode(w, http.StatusConflict, codeLoopNotRunning,
				"loop %s is not running", loopRecord.Name)
			return
		}
		switch err := actor.Power(verb); {
		case errors.Is(err, runtime.ErrUnsupported):
			server.jsonErrCode(w, http.StatusConflict, codeNoWorkstation,
				"loop %s runs on the %s runtime, which has no workstation to %s", loopRecord.Name, loopRecord.Runtime, verb)
			return
		case err != nil:
			server.jsonErr(w, http.StatusInternalServerError, "%s: %v", verb, err)
			return
		}
		if fresh, err := server.Store.Loops().Get(r.Context(), loopRecord.ID); err == nil {
			loopRecord = fresh
		}
		writeJSON(w, 200, server.view(r.Context(), loopRecord))
	}
}

// handleAcknowledge clears the loop's open problem for a symptom as the
// operator's doing (ADR-0053): the owner hears that it was, and the
// symptom's watch starts over, save that a turn past its limit doesn't open
// turn_stuck again. Acknowledging a symptom with nothing open changes
// nothing.
func (server *Server) handleAcknowledge(w http.ResponseWriter, r *http.Request) {
	loopRecord := server.loopByName(w, r)
	if loopRecord == nil {
		return
	}
	symptom := r.PathValue("symptom")
	if symptom != store.SymptomWorkstationDown && symptom != store.SymptomTurnErrors && symptom != store.SymptomTurnStuck &&
		symptom != store.SymptomWakeMissed && symptom != store.SymptomSendFailed && symptom != store.SymptomCloudAddress &&
		symptom != store.SymptomCloudConnections && symptom != store.SymptomUsageLimit {
		server.jsonErr(w, http.StatusBadRequest, "unknown symptom %q: want %s, %s, %s, %s, %s, %s, %s or %s", symptom, store.SymptomWorkstationDown,
			store.SymptomTurnErrors, store.SymptomTurnStuck, store.SymptomWakeMissed, store.SymptomSendFailed, store.SymptomCloudAddress,
			store.SymptomCloudConnections, store.SymptomUsageLimit)
		return
	}
	actor, ok := server.Manager.Get(loopRecord.ID)
	if !ok {
		server.jsonErrCode(w, http.StatusConflict, codeLoopNotRunning,
			"loop %s is not running", loopRecord.Name)
		return
	}
	// the two problems an actor that stopped answering shows are
	// acknowledged outside it
	switch symptom {
	case store.SymptomWakeMissed:
		actor.AcknowledgeMissedWake(loopRecord.ID, loopRecord.Name)
	case store.SymptomTurnStuck:
		actor.AcknowledgeStuckTurn(loopRecord.ID, loopRecord.Name)
	default:
		actor.Acknowledge(symptom)
	}
	writeJSON(w, 200, server.view(r.Context(), loopRecord))
}

func (server *Server) handleResume(w http.ResponseWriter, r *http.Request) {
	loopRecord := server.loopByName(w, r)
	if loopRecord == nil {
		return
	}
	if _, err := server.resumeLoop(r.Context(), loopRecord, ""); err != nil {
		server.Log.Error("resume: store the status", "loop", loopRecord.Name, "err", err)
	}
	writeJSON(w, 200, server.view(r.Context(), loopRecord))
}

// resumeLoop starts the loop again: its status, then its actor and its
// schedule. A non-empty pausedBy resumes it only while its pauser starts
// with that, checked in the status's write, and reports whether it did
// (ADR-0067). With "" the actor and the schedule resume even when the
// status's write fails, as the control room's Resume always has.
func (server *Server) resumeLoop(ctx context.Context, loopRecord *store.Loop, pausedBy string) (bool, error) {
	at := time.Now().UnixMilli()
	resumed, err := server.Store.Loops().Resume(ctx, loopRecord.ID, pausedBy, at)
	if pausedBy != "" && !resumed {
		return false, err
	}
	loopRecord.Status, loopRecord.PausedBy, loopRecord.UpdatedAt = store.StatusActive, "", at
	if actor, ok := server.Manager.Get(loopRecord.ID); ok {
		actor.Resume()
	}
	server.Sched.Resume(loopRecord.ID)
	return true, err
}

func (server *Server) handleWake(w http.ResponseWriter, r *http.Request) {
	loopRecord := server.loopByName(w, r)
	if loopRecord == nil {
		return
	}
	server.Manager.Tick(loopRecord.ID)
	writeJSON(w, 200, map[string]bool{"woken": true})
}

func (server *Server) handleKill(w http.ResponseWriter, r *http.Request) {
	loopRecord := server.loopByName(w, r)
	if loopRecord == nil {
		return
	}
	if actor, ok := server.Manager.Get(loopRecord.ID); ok {
		if err := actor.Kill(); err != nil {
			server.jsonErr(w, http.StatusInternalServerError, "the loop is killed, but its cloud session's token was not revoked, so the session can still reach the hub; killing it again retries the revocation: %v", err)
			return
		}
	}
	writeJSON(w, 200, map[string]bool{"killed": true})
}

// handleRotate queues an operator-asked context rotation (ADR-0022): the
// loop writes its handoff note at the next quiet boundary and continues on
// a fresh session seeded from it. It answers 202 before the rotation lands;
// the loop's current_session_id changing says it has.
func (server *Server) handleRotate(w http.ResponseWriter, r *http.Request) {
	loopRecord := server.loopByName(w, r)
	if loopRecord == nil {
		return
	}
	actor, ok := server.Manager.Get(loopRecord.ID)
	if !ok {
		server.jsonErr(w, 409, "loop has no running actor")
		return
	}
	if err := actor.Rotate(store.RotationReasonOperator); err != nil {
		server.jsonErr(w, 409, "%v", err)
		return
	}
	writeJSON(w, 202, map[string]bool{"rotating": true})
}

// notCarried is what a rehome leaves on the host, for the operator to give
// the workstation another way if the loop needs it: through the loop's
// secrets and connections, or the workstation's image (#624).
var notCarried = []string{
	"files on the host outside the auto-memory, the workspace among them",
	"SSH keys, git and gh credentials, and every other login on the host",
	"the host user's Claude settings, CLAUDE.md, skills, agents, plugins and MCP servers",
	"tools installed on the host",
}

// handleRehome moves a bare loop into a docker workstation (#624). The move
// lands at the rotation it asks for, after the loop's handoff turn, so the
// answer is the promise; a loop with no session moves before it is given.
func (server *Server) handleRehome(w http.ResponseWriter, r *http.Request) {
	loopRecord := server.loopByName(w, r)
	if loopRecord == nil {
		return
	}
	if loopRecord.Runtime != store.RuntimeBare && loopRecord.Runtime != "" {
		server.jsonErr(w, 409, "%v", loop.ErrNotBare)
		return
	}
	if server.RuntimeAvailable != nil {
		if err := server.RuntimeAvailable(r.Context(), store.RuntimeDocker); err != nil {
			server.jsonErr(w, 400, "docker runtime unavailable: %v", err)
			return
		}
	}
	if server.LoopListenerReachable != nil {
		if err := server.LoopListenerReachable(r.Context()); err != nil {
			server.jsonErrCode(w, 400, codeLoopListenerUnreachable, "%v", err)
			return
		}
	}
	actor, ok := server.Manager.Get(loopRecord.ID)
	if !ok {
		server.jsonErr(w, 409, "loop has no running actor")
		return
	}
	if err := actor.Rehome(); err != nil {
		server.jsonErr(w, 409, "%v", err)
		return
	}
	server.loopChanged(r.Context(), loopRecord.ID)
	writeJSON(w, 202, map[string]any{
		"rehoming":    true,
		"left_behind": loopRecord.WorkspacePath,
		"not_carried": notCarried,
	})
}

type postMessageReq struct {
	Author string `json:"author"`
	Text   string `json:"text"`
	// Destination is the composer's declared destination (ADR-0026):
	// control_room, the default and the only one, keeps the message in the
	// loop's web thread. A channel is posted to at its own route, since
	// the fleet channel retired (ADR-0068).
	Destination string `json:"destination"`
	// AttachmentID is a file uploaded to POST /api/attachments to send
	// with the message (#460), 0 for none.
	AttachmentID int64 `json:"attachment_id"`
}

func (server *Server) handleLoopMessage(w http.ResponseWriter, r *http.Request) {
	loopRecord := server.loopByName(w, r)
	if loopRecord == nil {
		return
	}
	var req postMessageReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Text) == "" {
		server.jsonErr(w, 400, "author and non-empty text required")
		return
	}
	dest := defaultStr(req.Destination, store.ConversationControlRoom)
	if dest != store.ConversationControlRoom {
		server.jsonErr(w, 400, "destination must be %s; post to a channel at /api/channels/{name}/messages", store.ConversationControlRoom)
		return
	}
	err := server.Router.Ingest(r.Context(), route.InboundMessage{
		Origin:       store.OriginWeb,
		Author:       authorOf(r, req.Author),
		Text:         req.Text,
		ImplicitTo:   loopRecord.ID,
		Conversation: dest,
		UploadID:     req.AttachmentID,
		UploadSender: uploadSenderOf(callerOf(r)),
	})
	if err != nil {
		server.ingestErr(w, err)
		return
	}
	writeJSON(w, 202, map[string]bool{"queued": true})
}

func (server *Server) handleLoopEvents(w http.ResponseWriter, r *http.Request) {
	loopRecord := server.loopByName(w, r)
	if loopRecord == nil {
		return
	}
	limit := queryInt(r, "limit", 200)
	// Which end of the timeline the page is reading from. after_id follows
	// the tail — the default, and what a page polling for new events wants.
	// before_id asks for the newest window instead, so a loop with thousands
	// of events can be opened on its recent history in one request rather
	// than on the first 200 events of its life (#119); 0 means "the newest
	// end", the mirror of after_id 0. Either way the page comes back oldest
	// first.
	query := r.URL.Query()
	var events []*store.Event
	var err error
	if query.Has("before_id") {
		beforeID, _ := strconv.ParseInt(query.Get("before_id"), 10, 64)
		events, err = server.Store.Events().ListByLoopBefore(r.Context(), loopRecord.ID, beforeID, limit)
	} else {
		afterID, _ := strconv.ParseInt(query.Get("after_id"), 10, 64)
		events, err = server.Store.Events().ListByLoop(r.Context(), loopRecord.ID, afterID, limit)
	}
	if err != nil {
		server.jsonErr(w, 500, "%v", err)
		return
	}
	if events == nil {
		events = []*store.Event{}
	}
	writeJSON(w, 200, events)
}

func (server *Server) handleLoopTurns(w http.ResponseWriter, r *http.Request) {
	loopRecord := server.loopByName(w, r)
	if loopRecord == nil {
		return
	}
	turns, err := server.Store.Turns().ListByLoop(r.Context(), loopRecord.ID, queryInt(r, "limit", 50))
	if err != nil {
		server.jsonErr(w, 500, "%v", err)
		return
	}
	if turns == nil {
		turns = []*store.Turn{}
	}
	writeJSON(w, 200, turns)
}

func (server *Server) handleTelegramStatus(w http.ResponseWriter, r *http.Request) {
	loopRecord := server.loopByName(w, r)
	if loopRecord == nil {
		return
	}
	status := map[string]any{
		"configured":   loopRecord.TGBotToken != "",
		"bot_username": loopRecord.TGBotUsername,
	}
	if telegram := server.Surfaces[store.SurfaceTelegram]; telegram != nil {
		status["bridge"] = telegram.Status(loopRecord.ID)
	}
	writeJSON(w, 200, status)
}

// --- operator settings (ADR-0017: stored server-side, presence-only on read) ---

// settingsView reports operator settings — secrets as presence only (the
// Claude setup-token is write-only, like a loop's bot token), plain values
// as themselves. The rotation thresholds are always the effective values,
// defaults included.
type settingsView struct {
	// ClaudeTokenSet is whether the hub has a Claude token for contained
	// loops to run on: a Claude login, or a setup-token while none is
	// signed in (ADR-0058).
	ClaudeTokenSet      bool `json:"claude_token_set"`
	ContextArmPercent   int  `json:"context_arm_percent"`
	ContextForcePercent int  `json:"context_force_percent"`
	// The plan cap's thresholds, percentages of each plan window with 0 for
	// off, the defaults included (ADR-0047).
	PlanCapFiveHourPercent int `json:"plan_cap_five_hour_percent"`
	PlanCapSevenDayPercent int `json:"plan_cap_seven_day_percent"`
	// HealthErrorTurns is how many errored turns in a row tell a loop's
	// owner, 0 for never, the default included (ADR-0053).
	HealthErrorTurns int `json:"health_error_turns"`
	// HealthTurnMinutes is how many minutes a turn runs before its loop's
	// owner is told, 0 for never, the default included (#1142). A change
	// holds from each loop's next turn.
	HealthTurnMinutes int `json:"health_turn_minutes"`
	// HealthWakeGraceMinutes is how many minutes a wake a loop owes goes
	// without a turn before its owner is told, 0 for never, the default
	// included (#1143).
	HealthWakeGraceMinutes int `json:"health_wake_grace_minutes"`
	// HealthSendGraceMinutes is how many minutes a loop's send stays
	// undelivered and unresolved before its owner is told, 0 for never, the
	// default included (#1144).
	HealthSendGraceMinutes int `json:"health_send_grace_minutes"`
	// HealthSendAckMinutes is how many minutes acknowledging a loop's
	// send_failed alert silences the failures it covered, 0 for until each
	// is resolved, the default included (#1588).
	HealthSendAckMinutes int `json:"health_send_ack_minutes"`
	// ModelListReadDaily is whether the hub reads each Claude login's
	// model list, daily and on request, and offers it (ADR-0076).
	ModelListReadDaily bool `json:"model_list_read_daily"`
	// BareAllowed is how the control room knows whether to offer an
	// uncontained loop at all (#255): the choice is the operator's, taken
	// at the terminal when the hub was started, and a form that offered it
	// anyway would be offering a create the API refuses (#254).
	BareAllowed bool `json:"bare_allowed"`
	// DefaultRuntime is the kind a loop gets when a create request names
	// none: the value handleCreateLoop falls back to, so New loop can start
	// its runtime choice where the API would land anyway (#255).
	DefaultRuntime string `json:"default_runtime"`
	// ClaudeVersion is the `claude` CLI this hub found at start, "" when it
	// found none. It describes the host rather than its liveness, so it is
	// served here, behind the operator credential, and not on health (#258).
	ClaudeVersion string `json:"claude_version"`
}

func (server *Server) settingsView(ctx context.Context) (settingsView, error) {
	token, err := server.claudeToken(ctx)
	if err != nil {
		return settingsView{}, err
	}
	signedIn, err := server.cloudAccountSet(ctx)
	if err != nil {
		return settingsView{}, err
	}
	listsOn := false
	if server.ModelLists != nil {
		if listsOn, err = server.ModelLists.On(ctx); err != nil {
			return settingsView{}, err
		}
	}
	arm, force := loop.RotationThresholds(ctx, server.Store.Settings(), server.Log)
	fiveHour, sevenDay := loop.PlanCapThresholds(ctx, server.Store.Settings(), server.Log)
	return settingsView{
		ModelListReadDaily:     listsOn,
		ClaudeTokenSet:         signedIn || token != "",
		ContextArmPercent:      arm,
		ContextForcePercent:    force,
		PlanCapFiveHourPercent: fiveHour,
		PlanCapSevenDayPercent: sevenDay,
		HealthErrorTurns:       loop.HealthErrorTurns(ctx, server.Store.Settings(), server.Log),
		HealthTurnMinutes:      loop.HealthTurnMinutes(ctx, server.Store.Settings(), server.Log),
		HealthWakeGraceMinutes: loop.HealthWakeGraceMinutes(ctx, server.Store.Settings(), server.Log),
		HealthSendGraceMinutes: loop.HealthSendGraceMinutes(ctx, server.Store.Settings(), server.Log),
		HealthSendAckMinutes:   loop.HealthSendAckMinutes(ctx, server.Store.Settings(), server.Log),
		BareAllowed:            server.BareAllowed,
		DefaultRuntime:         server.defaultRuntime(),
		ClaudeVersion:          server.ClaudeVer,
	}, nil
}

func (server *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	view, err := server.settingsView(r.Context())
	if err != nil {
		server.jsonErr(w, 500, "%v", err)
		return
	}
	writeJSON(w, 200, view)
}

type putSettingsReq struct {
	// nil leaves the token unchanged; "" clears it; otherwise it is validated
	// and stored.
	ClaudeOAuthToken *string `json:"claude_oauth_token"`
	// nil leaves a threshold unchanged; the pair is validated together
	// (percent of the model's window, 1–99, arm below force).
	ContextArmPercent   *int `json:"context_arm_percent"`
	ContextForcePercent *int `json:"context_force_percent"`
	// nil leaves a plan cap threshold unchanged; each is validated alone
	// (0-100, 0 for off), and a change re-judges the cap (ADR-0047).
	PlanCapFiveHourPercent *int `json:"plan_cap_five_hour_percent"`
	PlanCapSevenDayPercent *int `json:"plan_cap_seven_day_percent"`
	// nil leaves the error-turn threshold unchanged (0-100, 0 for off).
	HealthErrorTurns *int `json:"health_error_turns"`
	// nil leaves the turn_stuck limit unchanged (minutes 0-1440, 0 for off).
	HealthTurnMinutes *int `json:"health_turn_minutes"`
	// nil leaves the wake_missed grace unchanged (minutes 0-1440, 0 for off).
	HealthWakeGraceMinutes *int `json:"health_wake_grace_minutes"`
	// nil leaves the send_failed grace unchanged (minutes 0-1440, 0 for off).
	HealthSendGraceMinutes *int `json:"health_send_grace_minutes"`
	// nil leaves the send_failed acknowledgement's silence unchanged
	// (minutes 0-1440, 0 for until resolved).
	HealthSendAckMinutes *int `json:"health_send_ack_minutes"`
	// nil leaves the model lists as they are; false turns them off, so
	// the hub reads and offers none (ADR-0076).
	ModelListReadDaily *bool `json:"model_list_read_daily"`
}

func (server *Server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var req putSettingsReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		server.jsonErr(w, 400, "bad json: %v", err)
		return
	}
	// checked before anything is written, so a refused threshold leaves
	// the rest of the request unapplied too
	for _, percent := range []*int{req.PlanCapFiveHourPercent, req.PlanCapSevenDayPercent} {
		if percent != nil && !loop.ValidPlanCapPercent(*percent) {
			server.jsonErr(w, 400, "plan cap thresholds must be percentages 0-100, 0 for off (got %d)", *percent)
			return
		}
	}
	if req.HealthErrorTurns != nil && !loop.ValidHealthErrorTurns(*req.HealthErrorTurns) {
		server.jsonErr(w, 400, "health_error_turns must be a count of turns 0-100, 0 for off (got %d)", *req.HealthErrorTurns)
		return
	}
	if req.HealthTurnMinutes != nil && !loop.ValidHealthTurnMinutes(*req.HealthTurnMinutes) {
		server.jsonErr(w, 400, "health_turn_minutes must be minutes 0-1440, 0 for off (got %d)", *req.HealthTurnMinutes)
		return
	}
	if req.HealthWakeGraceMinutes != nil && !loop.ValidHealthWakeGraceMinutes(*req.HealthWakeGraceMinutes) {
		server.jsonErr(w, 400, "health_wake_grace_minutes must be minutes 0-1440, 0 for off (got %d)", *req.HealthWakeGraceMinutes)
		return
	}
	if req.HealthSendGraceMinutes != nil && !loop.ValidHealthSendGraceMinutes(*req.HealthSendGraceMinutes) {
		server.jsonErr(w, 400, "health_send_grace_minutes must be minutes 0-1440, 0 for off (got %d)", *req.HealthSendGraceMinutes)
		return
	}
	if req.HealthSendAckMinutes != nil && !loop.ValidHealthSendAckMinutes(*req.HealthSendAckMinutes) {
		server.jsonErr(w, 400, "health_send_ack_minutes must be minutes 0-1440, 0 for until resolved (got %d)", *req.HealthSendAckMinutes)
		return
	}
	if req.ClaudeOAuthToken != nil {
		token := ""
		if strings.TrimSpace(*req.ClaudeOAuthToken) != "" {
			validated, err := validateClaudeToken(*req.ClaudeOAuthToken)
			if err != nil {
				server.jsonErr(w, 400, "%v", err)
				return
			}
			token = validated
		}
		if code, err := server.setSetupToken(r.Context(), token); err != nil {
			server.jsonErr(w, code, "%v", err)
			return
		}
		server.secretsChanged(r.Context())
		// a setup-token cleared under a Claude login leaves the hub's
		// Claude token as it was
		hubToken, err := loop.HubClaudeToken(r.Context(), server.Store)
		if err == nil && (token != "" || hubToken == "") {
			err = server.loginTokenChanged(r.Context(), hubToken)
		}
		if err != nil {
			server.jsonErr(w, 500, "%v", err)
			return
		}
	}
	if req.ContextArmPercent != nil || req.ContextForcePercent != nil {
		server.settingsMu.Lock()
		defer server.settingsMu.Unlock()
		arm, force := loop.RotationThresholds(r.Context(), server.Store.Settings(), server.Log)
		if req.ContextArmPercent != nil {
			arm = *req.ContextArmPercent
		}
		if req.ContextForcePercent != nil {
			force = *req.ContextForcePercent
		}
		if !loop.ValidThresholds(arm, force) {
			server.jsonErr(w, 400, "rotation thresholds must be percentages 1-99 with arm below force (got arm %d, force %d)", arm, force)
			return
		}
		if err := server.Store.Settings().Set(r.Context(), store.SettingContextArmPercent, strconv.Itoa(arm)); err != nil {
			server.jsonErr(w, 500, "%v", err)
			return
		}
		if err := server.Store.Settings().Set(r.Context(), store.SettingContextForcePercent, strconv.Itoa(force)); err != nil {
			server.jsonErr(w, 500, "%v", err)
			return
		}
	}
	if req.PlanCapFiveHourPercent != nil || req.PlanCapSevenDayPercent != nil {
		for _, threshold := range []struct {
			key     string
			percent *int
		}{
			{store.SettingPlanCapFiveHourPercent, req.PlanCapFiveHourPercent},
			{store.SettingPlanCapSevenDayPercent, req.PlanCapSevenDayPercent},
		} {
			if threshold.percent == nil {
				continue
			}
			if err := server.Store.Settings().Set(r.Context(), threshold.key, strconv.Itoa(*threshold.percent)); err != nil {
				server.jsonErr(w, 500, "%v", err)
				return
			}
		}
		// a raised or cleared threshold lifts the cap and wakes the loops;
		// a lowered one caps them at their next quiet boundary
		if err := server.PlanCap.Refresh(r.Context()); err != nil {
			server.jsonErr(w, 500, "%v", err)
			return
		}
	}
	if req.HealthErrorTurns != nil {
		if err := server.Store.Settings().Set(r.Context(), store.SettingHealthErrorTurns, strconv.Itoa(*req.HealthErrorTurns)); err != nil {
			server.jsonErr(w, 500, "%v", err)
			return
		}
	}
	if req.HealthTurnMinutes != nil {
		if err := server.Store.Settings().Set(r.Context(), store.SettingHealthTurnMinutes, strconv.Itoa(*req.HealthTurnMinutes)); err != nil {
			server.jsonErr(w, 500, "%v", err)
			return
		}
	}
	if req.HealthWakeGraceMinutes != nil {
		if err := server.Store.Settings().Set(r.Context(), store.SettingHealthWakeGraceMinutes, strconv.Itoa(*req.HealthWakeGraceMinutes)); err != nil {
			server.jsonErr(w, 500, "%v", err)
			return
		}
	}
	if req.HealthSendGraceMinutes != nil {
		if err := server.Store.Settings().Set(r.Context(), store.SettingHealthSendGraceMinutes, strconv.Itoa(*req.HealthSendGraceMinutes)); err != nil {
			server.jsonErr(w, 500, "%v", err)
			return
		}
	}
	if req.HealthSendAckMinutes != nil {
		if err := server.Store.Settings().Set(r.Context(), store.SettingHealthSendAckMinutes, strconv.Itoa(*req.HealthSendAckMinutes)); err != nil {
			server.jsonErr(w, 500, "%v", err)
			return
		}
	}
	if req.ModelListReadDaily != nil && server.ModelLists != nil {
		if err := server.ModelLists.SetOn(r.Context(), *req.ModelListReadDaily); err != nil {
			server.jsonErr(w, 500, "%v", err)
			return
		}
	}
	view, err := server.settingsView(r.Context())
	if err != nil {
		server.jsonErr(w, 500, "%v", err)
		return
	}
	writeJSON(w, 200, view)
}

// setSetupToken stores the setup-token, "" to clear it, and answers the
// status a failure gets. The default Claude login supersedes the
// setup-token, so one is refused while it is signed in (ADR-0058). The
// check and the write hold its lock, so a sign-in can't land between
// them.
func (server *Server) setSetupToken(ctx context.Context, token string) (int, error) {
	server.lockLogin(store.DefaultClaudeLogin)
	defer server.unlockLogin(store.DefaultClaudeLogin)
	if token != "" {
		switch signedIn, err := server.cloudAccountSet(ctx); {
		case err != nil:
			return 500, err
		case signedIn:
			return 409, errors.New("a Claude login is signed in, and it replaces the setup-token: sign out first")
		}
	}
	if err := server.Store.Settings().Set(ctx, store.SettingClaudeOAuthToken, token); err != nil {
		return 500, err
	}
	return 0, nil
}

// claudeToken reads the stored setup-token, mapping an unset key to empty so
// callers can treat "never configured" and "" alike.
func (server *Server) claudeToken(ctx context.Context) (string, error) {
	token, err := server.Store.Settings().Get(ctx, store.SettingClaudeOAuthToken)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	return token, err
}

// claudeTokenPrefix is the observed shape of `claude setup-token` output
// (sk-ant-oat01-…); the sk-ant- namespace also covers API-key tokens, so the
// check stays lenient. This is the line most likely to need updating if the
// CLI changes its token format.
const claudeTokenPrefix = "sk-ant-"

// validateClaudeToken rejects obvious paste mistakes without a network call: a
// setup-token is one non-empty run of characters, of plausible length, in the
// sk-ant- namespace. It never proves the token authenticates — a well-formed
// but wrong token surfaces later as the loop's workstation going down.
func validateClaudeToken(raw string) (string, error) {
	token := strings.TrimSpace(raw)
	switch {
	case token == "":
		return "", fmt.Errorf("token is empty")
	case strings.ContainsFunc(token, unicode.IsSpace):
		return "", fmt.Errorf("token contains whitespace — check for a truncated or multi-line paste")
	case len(token) < 20:
		return "", fmt.Errorf("token is too short to be a setup-token")
	case !strings.HasPrefix(token, claudeTokenPrefix):
		return "", fmt.Errorf("token doesn't look like a setup-token (expected an %s… value from `claude setup-token`)", claudeTokenPrefix)
	}
	return token, nil
}

// handleLoopConversation serves one of the loop's private conversation
// threads: control_room (the default), owner_dm, or a dm:<name> (see
// handleLoopDM). The shared group has no per-loop thread — it lives on
// /api/activity.
func (server *Server) handleLoopConversation(w http.ResponseWriter, r *http.Request) {
	loopRecord := server.loopByName(w, r)
	if loopRecord == nil {
		return
	}
	kind := defaultStr(r.URL.Query().Get("conversation"), store.ConversationControlRoom)
	if store.IsDM(kind) {
		server.handleLoopDM(w, r, loopRecord, kind)
		return
	}
	if kind != store.ConversationControlRoom && kind != store.ConversationOwnerDM {
		server.jsonErr(w, 400, "conversation must be %s, %s or %s<name>", store.ConversationControlRoom, store.ConversationOwnerDM, store.DMDestinationPrefix)
		return
	}
	msgs, err := server.Store.Messages().ListConversation(r.Context(), kind, loopRecord.ID, queryInt(r, "limit", 100))
	if err != nil {
		server.jsonErr(w, 500, "%v", err)
		return
	}
	if msgs == nil {
		msgs = []*store.Message{}
	}
	server.writeMessages(w, r, msgs)
}

// postChannelReq is the operator's post to a channel from the control room.
type postChannelReq struct {
	Author string `json:"author"`
	Text   string `json:"text"`
	// ReplyToID is the channel's message this post answers, or 0 for
	// a plain post.
	ReplyToID int64 `json:"reply_to_id"`
	// AttachmentID is as on a loop's composer (postMessageReq).
	AttachmentID int64 `json:"attachment_id"`
}

// channelReplyTarget checks that id names a message of the channel,
// answering the refusal itself when it does not. The operator picked a real
// message, so one that is missing means the page is stale, and one from
// another conversation would add its author to the channel's recipients:
// a private message's, or a loop's that is not in this channel. Both are
// refused with the codes a loop's own send gets for the same mistakes.
// Neither refusal says where the message is: walking ids, a member would
// map the private conversations they may not read (#719).
func (server *Server) channelReplyTarget(ctx context.Context, w http.ResponseWriter, id int64, channel string) bool {
	target, err := server.Store.Messages().Get(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		server.jsonErrCode(w, 400, route.ErrUnknownReplyTo, "no message %d to reply to", id)
		return false
	} else if err != nil {
		server.jsonErr(w, 500, "%v", err)
		return false
	}
	if want := store.ChannelDestination(channel); target.Destination() != want {
		server.jsonErrCode(w, 400, route.ErrCrossConversation,
			"message %d is not in %s; a reply stays in its own conversation", id, want)
		return false
	}
	return true
}

func (server *Server) handleActivity(w http.ResponseWriter, r *http.Request) {
	msgs, err := server.Store.Messages().List(r.Context(), queryInt(r, "limit", 100))
	if err != nil {
		server.jsonErr(w, 500, "%v", err)
		return
	}
	if msgs == nil {
		msgs = []*store.Message{}
	}
	server.writeMessages(w, r, msgs)
}

// handleUndelivered lists the sends the Fleet badge counts: messages that
// never reached their surface and that nobody has resolved, newest failure
// first (#263, #269). Activity cannot answer this — it is the newest hundred
// events across everything, so a failure from hours ago has scrolled out of
// it, which is the whole reason this route exists.
//
// The optional loop parameter narrows it to one loop's failures. That is the
// scope the Fleet badge already counts, so the per-loop pane and the badge
// that opens it run one predicate under one scope rather than two queries
// that have to be kept in agreement (#281). Narrowing here rather than in the
// browser also keeps the pane from reading every loop's rows to show one
// loop's, on a route that deliberately has no limit.
//
// It is a loop's name, like every other loop-addressed route, and resolved to
// the id the rows are keyed by. A name nothing matches is a 404 rather than
// an empty list: with a filter, silence is the same answer as a healthy loop,
// so a caller that passed the wrong thing would be told it has no failures.
//
// No limit, deliberately: a cap is what makes Activity unable to answer the
// question, and the set is bounded by the operator dealing with it rather
// than by a clock. A fleet that overflows this has a worse problem than
// paging.
//
// The rows are whole messages, text included, which is what the Activity feed
// already serves and sits behind the same operator credential (ADR-0030).
func (server *Server) handleUndelivered(w http.ResponseWriter, r *http.Request) {
	var loopID string
	if name := r.URL.Query().Get("loop"); name != "" {
		loopRecord, err := server.Store.Loops().GetByName(r.Context(), name)
		if errors.Is(err, store.ErrNotFound) {
			server.jsonErr(w, http.StatusNotFound, "loop %q not found", name)
			return
		}
		if err != nil {
			server.jsonErr(w, 500, "%v", err)
			return
		}
		loopID = loopRecord.ID
	}
	msgs, err := server.Store.Messages().Undelivered(r.Context(), loopID)
	if err != nil {
		server.jsonErr(w, 500, "%v", err)
		return
	}
	if msgs == nil {
		msgs = []*store.Message{}
	}
	server.writeMessages(w, r, msgs)
}

// handleRetrySend sends a failed message again, to the destination it was
// sent to the first time (#269). It answers 202 rather than 200: the send is
// the surface's, it is queued behind whatever that surface is already doing,
// and an outcome the operator can trust arrives as the row resolving or its
// error changing — not as this response.
//
// A message with nothing to retry is a 404 rather than a 409: from the
// operator's side the thing they clicked is not there, whether because
// another window already retried it, because it went through, or because the
// id names a message that never failed.
func (server *Server) handleRetrySend(w http.ResponseWriter, r *http.Request) {
	id, ok := server.messageID(w, r)
	if !ok {
		return
	}
	switch err := server.Router.RetrySend(r.Context(), id); {
	case err == nil:
		writeJSON(w, 202, map[string]bool{"retrying": true})
	case errors.Is(err, store.ErrNotFound), errors.Is(err, route.ErrNoUnresolvedFailure):
		server.jsonErr(w, 404, "no unresolved send failure for message %d", id)
	case errors.Is(err, route.ErrNoOwnerDMChat), errors.Is(err, route.ErrNoPrivateChat), errors.Is(err, route.ErrDMNotAllowed):
		// The retry would have nowhere to land, or nobody it may still
		// reach. Said as its own refusal because these are the cases the
		// operator can fix: the owner, or the person a dm:<name> message is
		// for, has to write to the bot once before a loop can DM them (#73,
		// ADR-0049), and a person blocked since has to be allowed again.
		server.jsonErr(w, 409, "%v", err)
	default:
		server.jsonErr(w, 500, "%v", err)
	}
}

// handleDismissSend resolves a failure without sending anything: the operator
// has read it and is done with it. The row keeps what failed and why — this
// takes it off their list, it does not rewrite history.
func (server *Server) handleDismissSend(w http.ResponseWriter, r *http.Request) {
	id, ok := server.messageID(w, r)
	if !ok {
		return
	}
	now := time.Now().UnixMilli()
	resolved, err := server.Store.Messages().ResolveSend(r.Context(), id, now, store.SendResolutionDismissed, 0)
	if err != nil {
		server.jsonErr(w, 500, "%v", err)
		return
	}
	if !resolved {
		server.jsonErr(w, 404, "no unresolved send failure for message %d", id)
		return
	}
	// a failed resend stands for the attempts before it, so they go with
	// it, as a loop's own dismissal takes them (#1586); the dismissal
	// itself is made, so a failure here is logged rather than answered
	if _, err := server.Store.Messages().ResolveResends(r.Context(), id, now, store.SendResolutionDismissed); err != nil {
		server.Log.Warn("dismiss the sends a dismissed resend stood for", "message", id, "err", err)
	}
	if message, err := server.Store.Messages().Get(r.Context(), id); err == nil && message.FromLoopID != "" {
		server.Bus.Publish(bus.Item{Kind: bus.KindSendOutcome, Payload: &surface.SendOutcome{LoopID: message.FromLoopID}})
	}
	writeJSON(w, 200, map[string]bool{"dismissed": true})
}

// messageID reads the {id} path value, answering 400 when it is not a number
// rather than looking up message zero.
func (server *Server) messageID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		server.jsonErr(w, 400, "message id must be a number")
		return 0, false
	}
	return id, true
}

// tgSenderView is a Telegram sender as Settings → Users and access reads it,
// with the name of the user it is linked to: "" for a sender allowed before
// ADR-0051, who keeps working, not linked (#731). Owns names the loops the
// sender holds as an unclaimed owner, the claim OwnerUnclaimed counts, so
// the control room needs no chat account id from the loop view (#1987).
type tgSenderView struct {
	*store.TGSender
	User string   `json:"user"`
	Owns []string `json:"owns"`
}

// slackSenderView is tgSenderView's Slack sender.
type slackSenderView struct {
	*store.SlackSender
	User string   `json:"user"`
	Owns []string `json:"owns"`
}

// unclaimedOwners maps each account that holds an unclaimed owner's claim,
// keyed as TGPerson and SlackPerson key them, to the names of the loops it
// holds, archived loops aside, as the start's count of them leaves them
// out.
func (server *Server) unclaimedOwners(ctx context.Context) (map[string][]string, error) {
	loops, err := server.Store.Loops().List(ctx)
	if err != nil {
		return nil, err
	}
	owners := map[string][]string{}
	for _, loopRecord := range loops {
		if loopRecord.Status == store.StatusArchived || !loopRecord.OwnerUnclaimed() {
			continue
		}
		person := store.TGPerson(loopRecord.OwnerTGUserID)
		if loopRecord.Surface() == store.SurfaceSlack {
			person = store.SlackPerson(loopRecord.OwnerSlackUserID)
		}
		owners[person] = append(owners[person], loopRecord.Name)
	}
	return owners, nil
}

// owned is the names a sender's row lists, an empty list for none.
func owned(owners map[string][]string, person string) []string {
	if names := owners[person]; names != nil {
		return names
	}
	return []string{}
}

func (server *Server) handleListSenders(w http.ResponseWriter, r *http.Request) {
	senders, err := server.Store.TGSenders().List(r.Context())
	if err != nil {
		server.jsonErr(w, 500, "%v", err)
		return
	}
	if senders == nil {
		senders = []*store.TGSender{}
	}
	if !seesPairCodes(callerOf(r)) {
		for _, sender := range senders {
			sender.PairCode = ""
		}
	}
	linked, err := server.Store.UserLinks().LinkedUsers(r.Context())
	if err != nil {
		server.jsonErr(w, 500, "%v", err)
		return
	}
	owners, err := server.unclaimedOwners(r.Context())
	if err != nil {
		server.jsonErr(w, 500, "%v", err)
		return
	}
	views := make([]tgSenderView, 0, len(senders))
	for _, sender := range senders {
		views = append(views, tgSenderView{sender, linked[store.TGPerson(sender.TGUserID)],
			owned(owners, store.TGPerson(sender.TGUserID))})
	}
	writeJSON(w, 200, views)
}

// --- env-var connections ---

// secretNameRe constrains an env-var connection's variable to a POSIX env
// identifier — what both `docker --env KEY` and the shell require.
var secretNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

const (
	maxSecretNameLen  = 128
	maxSecretValueLen = 16 * 1024
)

// codeNoSetupToken refuses a login check on a docker hub with no Claude
// token to check: neither a Claude login nor a setup-token.
const codeNoSetupToken = "no_setup_token"

// createLoopEnvVar creates a private env-var connection, which the store
// attaches to its owner, named as migration 0042 names a moved loop
// secret: the hub's name for a variable the operator set on one loop.
func (server *Server) createLoopEnvVar(ctx context.Context, connection *store.Connection, owner *store.Loop) error {
	var err error
	for range 3 { // six random hex characters meet another name rarely, and three times never
		connection.Name = loopSecretConnectionName(owner.Name, connection.Config.Env)
		if err = server.Store.Connections().Create(ctx, connection); !errors.Is(err, store.ErrDuplicate) {
			break
		}
	}
	return err
}

// loopSecretConnectionName joins a loop's name and a variable's in the
// connection alphabet: lower case, '_' as '-', cut to 25, then '-' and six
// random hex characters. A loop name may hold '_', so two pairs could
// otherwise meet on one name.
func loopSecretConnectionName(loop, env string) string {
	prefix := strings.ReplaceAll(strings.ToLower(loop+"-"+env), "_", "-")
	if len(prefix) > 25 {
		prefix = prefix[:25]
	}
	suffix := make([]byte, 3)
	_, _ = rand.Read(suffix)
	return prefix + "-" + hex.EncodeToString(suffix)
}

// secretsChanged tells the redactor to reload. A delete counts: the
// value is gone from the store, so a redactor still holding it would keep
// blanking text that no longer contains a secret.
func (server *Server) secretsChanged(ctx context.Context) {
	if server.SecretsChanged != nil {
		server.SecretsChanged(ctx)
	}
}

func validateSecretName(name string) error {
	switch {
	case name == "":
		return fmt.Errorf("secret name is empty")
	case len(name) > maxSecretNameLen:
		return fmt.Errorf("secret name too long (max %d chars)", maxSecretNameLen)
	case !secretNameRe.MatchString(name):
		return fmt.Errorf("secret name must be a valid env var identifier ([A-Za-z_][A-Za-z0-9_]*)")
	}
	return nil
}

func (server *Server) handleSenderStatus(status string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			server.jsonErr(w, 400, "bad sender id")
			return
		}
		sender, err := server.setTGSenderStatus(r.Context(), id, status)
		if err != nil {
			server.storeErr(w, err, "sender")
			return
		}
		writeJSON(w, 200, sender)
	}
}

// setTGSenderStatus sets a Telegram sender's status and tells the control
// room. One no longer allowed holds no unclaimed owner's claim any more,
// and isn't reached for the user they are linked to (ADR-0075).
func (server *Server) setTGSenderStatus(ctx context.Context, id int64, status string) (*store.TGSender, error) {
	if err := server.Store.TGSenders().SetStatus(ctx, id, status, time.Now().UnixMilli()); err != nil {
		return nil, err
	}
	sender, err := server.Store.TGSenders().Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if status != store.SenderAllowed {
		server.disownLoopsOf(ctx, id)
	}
	server.Bus.Publish(bus.Item{Kind: bus.KindAccess, Payload: sender.Frame()})
	return sender, nil
}

// disownLoopsOf ends the claims of a sender who may no longer reach the
// fleet, as an unclaimed owner (ADR-0075): otherwise blocking or
// deleting someone leaves the loops they hold still messaging them
// privately. A user's ownership stays, and owner_dm is refused while their
// sender is blocked (decision 5).
func (server *Server) disownLoopsOf(ctx context.Context, tgUserID int64) {
	if err := server.Store.Loops().DropClaims(ctx, store.TGPerson(tgUserID), time.Now().UnixMilli()); err != nil {
		server.Log.Error("disown loops", "err", err)
	}
}

type putOwnerReq struct {
	// User names the owner as a hub user (#731). It is the only way to
	// name one: the sender ids the route took before are retired (#775).
	User string `json:"user"`
}

// Refusal codes for an owner named as a user.
const (
	codeUnknownUser = "unknown_user"
	codeNoLink      = "no_link"
)

// handlePutOwner sets a loop's owner, named as a hub user and stored as
// the user (#731, #775, ADR-0075), ending any unclaimed owner's claim.
// The user needs no link on the loop's surface: owner_dm reaches them
// through one once they link, and is refused with the reason until then
// (decision 3). The captured chat belonged to the previous person, so it
// is no longer used, and on Telegram the new owner's first DM to this bot
// captures theirs.
func (server *Server) handlePutOwner(w http.ResponseWriter, r *http.Request) {
	loopRecord := server.loopByName(w, r)
	if loopRecord == nil {
		return
	}
	var req putOwnerReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		server.jsonErr(w, 400, "bad json")
		return
	}
	if req.User == "" {
		server.jsonErr(w, 400, `name the owner as a user: {"user": "<name>"}`)
		return
	}
	user, err := server.Store.Users().GetByName(r.Context(), req.User)
	if errors.Is(err, store.ErrNotFound) {
		server.refuse(w, &requestError{status: http.StatusBadRequest, code: codeUnknownUser, msg: "no user is named " + req.User})
		return
	} else if err != nil {
		server.storeErr(w, err, "user")
		return
	}
	if loopRecord.OwnerUserID != user.ID {
		if err := server.Store.Loops().SetOwnerUser(r.Context(), loopRecord.ID, user.ID, time.Now().UnixMilli()); err != nil {
			server.storeErr(w, err, "loop")
			return
		}
		if loopRecord, err = server.Store.Loops().Get(r.Context(), loopRecord.ID); err != nil {
			server.storeErr(w, err, "loop")
			return
		}
	}
	writeJSON(w, 200, server.view(r.Context(), loopRecord))
}

// handleOwnerCandidates lists every user an admin may name as the loop's
// owner, name-sorted, with whether owner_dm would reach them on its
// surface: "" when it would, else no_link, blocked or other_workspace,
// worked out as the loop's own view works out its owner's (ADR-0075). It
// is the admin's list of users for the owner picker, since the users
// route is an owner's, and it names no chat account.
func (server *Server) handleOwnerCandidates(w http.ResponseWriter, r *http.Request) {
	loopRecord := server.loopByName(w, r)
	if loopRecord == nil {
		return
	}
	candidates, err := server.Store.Loops().OwnerReaches(r.Context(), loopRecord.ID)
	if err != nil {
		server.storeErr(w, err, "loop")
		return
	}
	writeJSON(w, http.StatusOK, candidates)
}

func (server *Server) handleDeleteSender(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		server.jsonErr(w, 400, "bad sender id")
		return
	}
	if err := server.Store.TGSenders().Delete(r.Context(), id); err != nil {
		server.jsonErr(w, 500, "%v", err)
		return
	}
	server.disownLoopsOf(r.Context(), id)
	server.Bus.Publish(bus.Item{Kind: bus.KindAccess, Payload: map[string]any{"deleted": id, "surface": store.SurfaceTelegram}})
	writeJSON(w, 200, map[string]bool{"deleted": true})
}

type inspectReq struct {
	Path string `json:"path"`
}

func (server *Server) handleWorkspaceInspect(w http.ResponseWriter, r *http.Request) {
	var req inspectReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		server.jsonErr(w, 400, "bad json")
		return
	}
	abs, err := filepath.Abs(strings.TrimSpace(req.Path))
	if err != nil {
		server.jsonErr(w, 400, "%v", err)
		return
	}
	info, statErr := os.Stat(abs)
	exists := statErr == nil && info.IsDir()
	writeJSON(w, 200, map[string]any{
		"path":   abs,
		"exists": exists,
		"is_git": exists && gitws.IsGitRepo(abs),
	})
}

// onGlobalStream reports whether the hub-wide stream carries item. A
// send's outcome never streams, on this stream or a loop's: it is the
// hub's own bookkeeping for the send_failed check (#1144).
func onGlobalStream(item bus.Item) bool {
	return item.Kind != bus.KindAgentEvent && item.Kind != bus.KindUser && item.Kind != bus.KindSendOutcome
}

// onLoopStream reports whether the stream of loop id carries item.
func onLoopStream(id string, item bus.Item) bool {
	switch item.Kind {
	case bus.KindSendOutcome:
		return false
	case bus.KindMessage:
		mp, ok := item.Payload.(*route.MessagePayload)
		return ok && (mp.FromLoopID == id || slices.Contains(mp.DeliveredTo, id))
	}
	return item.LoopID == id
}

func (server *Server) handleGlobalStream(w http.ResponseWriter, r *http.Request) {
	access, err := server.openStreamAccess(r.Context(), callerOf(r))
	if err != nil {
		server.jsonErr(w, 500, "%v", err)
		return
	}
	serveSSE(w, r, server.Bus, func(item bus.Item) bool {
		access.notice(item)
		return onGlobalStream(item)
	}, func(item bus.Item) (bool, error) { return access.admits(r.Context(), item) })
}

func (server *Server) handleLoopStream(w http.ResponseWriter, r *http.Request) {
	loopRecord := server.loopByName(w, r)
	if loopRecord == nil {
		return
	}
	access, err := server.openStreamAccess(r.Context(), callerOf(r))
	if err != nil {
		server.jsonErr(w, 500, "%v", err)
		return
	}
	id := loopRecord.ID
	serveSSE(w, r, server.Bus, func(item bus.Item) bool {
		access.notice(item)
		return onLoopStream(id, item)
	}, func(item bus.Item) (bool, error) { return access.admits(r.Context(), item) })
}

// routeMethods are the methods apiFallback asks the mux about.
var routeMethods = []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}

// apiFallback answers an /api/ request no route took. A ServeMux synthesises
// 405 only when no pattern matched at all, and this one, like the control
// room's catch-all behind it, matches every method at every path; so it asks
// the mux itself which methods the path would have taken. Some: 405 with
// Allow. None: 404. Either way JSON, and never index.html at an API URL
// (#245).
func (server *Server) apiFallback(mux *http.ServeMux) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var allowed []string
		for _, method := range routeMethods {
			probe := r.Clone(r.Context())
			probe.Method = method
			if _, pattern := mux.Handler(probe); pattern != "/api/" && pattern != "" {
				allowed = append(allowed, method)
			}
		}
		if len(allowed) == 0 {
			server.jsonErr(w, http.StatusNotFound, "no such route: %s", r.URL.Path)
			return
		}
		w.Header().Set("Allow", strings.Join(allowed, ", "))
		server.jsonErr(w, http.StatusMethodNotAllowed, "%s takes %s", r.URL.Path, strings.Join(allowed, ", "))
	}
}

// handleUI serves the embedded SPA with an index.html fallback. No other
// site may frame any of it, so a framed page can't lay a control-room
// button, an agent's approval above all, under someone else's click
// (ADR-0067).
func (server *Server) handleUI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
	path := strings.TrimPrefix(r.URL.Path, "/")
	if path == "" {
		path = "index.html"
	}
	if file, err := server.WebFS.Open(path); err == nil {
		file.Close()
		http.ServeFileFS(w, r, server.WebFS, path)
		return
	}
	http.ServeFileFS(w, r, server.WebFS, "index.html")
}

// --- small utils ---

func defaultInt(value, fallback int) int {
	if value <= 0 {
		return fallback
	}
	return value
}

func defaultStr(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func queryInt(r *http.Request, key string, fallback int) int {
	if value, err := strconv.Atoi(r.URL.Query().Get(key)); err == nil && value > 0 {
		return value
	}
	return fallback
}

// Ids are creation-ordered: base36 nanoseconds behind a type prefix.
func loopID() string { return mintID("loop_") }
func ruleID() string { return mintID("rule_") }

func mintID(prefix string) string {
	return prefix + strconv.FormatInt(time.Now().UnixNano(), 36)
}

// Why a loop's owner can't be reached, beside the store's OwnerReach
// values: the loop has no owner at all, or no surface to reach one on.
const (
	ownerNone      = "no_owner"
	ownerNoSurface = "no_surface"
)

// ownerReach reports whether owner_dm has a person to reach on the loop's
// surface and, when it hasn't, why (ADR-0075).
func ownerReach(loopRecord *store.Loop) (bool, string) {
	switch {
	case loopRecord.OwnerConfigured():
		return true, ""
	case loopRecord.OwnerReach != "":
		return false, loopRecord.OwnerReach
	case loopRecord.OwnerUserID == "" && !loopRecord.OwnerUnclaimed():
		return false, ownerNone
	}
	return false, ownerNoSurface
}

// unclaimedOwner names the account that owns the loop without belonging
// to any user, the one OwnerUnclaimed counts: on the loop's own surface,
// or Telegram for a loop with none. It names it by its public name: the
// Telegram handle or the Slack display name, else the other name the hub
// knows, and the account id only beside the surface's name when it knows
// neither (ADR-0075).
func (server *Server) unclaimedOwner(ctx context.Context, loopRecord *store.Loop) *unclaimedOwnerView {
	if loopRecord.Surface() == store.SurfaceSlack {
		out := &unclaimedOwnerView{Surface: store.SurfaceSlack, Name: "Slack user " + loopRecord.OwnerSlackUserID}
		if sender, err := server.Store.SlackSenders().Get(ctx, loopRecord.OwnerSlackUserID); err == nil {
			out.Name = defaultStr(sender.Display, defaultStr(sender.Username, out.Name))
		}
		return out
	}
	out := &unclaimedOwnerView{Surface: store.SurfaceTelegram,
		Name: "Telegram user " + strconv.FormatInt(loopRecord.OwnerTGUserID, 10)}
	if sender, err := server.Store.TGSenders().Get(ctx, loopRecord.OwnerTGUserID); err == nil {
		switch {
		case strings.TrimSpace(sender.Username) != "":
			out.Name = "@" + sender.Username
		case strings.TrimSpace(sender.Display) != "":
			out.Name = sender.Display
		}
	}
	return out
}
