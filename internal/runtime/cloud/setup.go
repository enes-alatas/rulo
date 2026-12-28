package cloud

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/enes-alatas/rulo/internal/attach"
	"github.com/enes-alatas/rulo/internal/claude"
)

// HooksPath is the cloud listener's route for the session's hooks, beside
// /mcp (ADR-0059).
const HooksPath = "/hooks"

// AttachPath is the cloud listener's route for the file a session's
// send_message attaches, which its hook posts ahead of the call
// (ADR-0073).
const AttachPath = HooksPath + "/attach"

// SendMessageTool is the hub's send_message as the session's CLI names
// it, whose hook posts the file a call attaches (ADR-0073).
const SendMessageTool = "mcp__" + claude.HubMCPServer + "__send_message"

// LegacySendMessageTool is the hub's send_message as the CLI names it in an
// environment set up before the rename, whose hook posts under it until
// the operator pastes the setup script again (ADR-0074).
//
// until 1.1 (ADR-0074)
const LegacySendMessageTool = "mcp__" + claude.LegacyHubMCPServer + "__send_message"

// hookAttach is the hook script's argument for SendMessageTool's
// PreToolUse hook, apart from the add_repo guard's.
const hookAttach = "attach"

// attachHookTimeout is the seconds the CLI lets SendMessageTool's hook
// run, past its default of 60: 20 MB over a slow tunnel. curl's own
// bound, attachCurlTimeout, is inside it.
const (
	attachHookTimeout = 180
	attachCurlTimeout = 150
)

// SessionHeader is the header the session's MCP client sends its session's
// ID in, as CLAUDE_CODE_REMOTE_SESSION_ID names it (ADR-0061).
const SessionHeader = "X-Rulo-Session"

// LegacySessionHeader is the header an environment set up before the
// rename sends its session's ID in, until the operator pastes the setup
// script again.
//
// until 1.1 (ADR-0074)
const LegacySessionHeader = "X-Spool-Session"

// The hook events the session posts, as the CLI names them in a hook's
// input.
const (
	HookSessionStart = "SessionStart"
	HookStop         = "Stop"
	// HookStopFailure ends a turn the API failed instead of Stop, which
	// the CLI then doesn't run (#1280): its input names the error.
	HookStopFailure = "StopFailure"
)

// hookMatcher is the SessionStart sources the hook posts: a session's
// first start, and a compaction or a /clear, after which the context the
// first start added is gone and the prompt is added again (ADR-0061). A
// machine resumed after a reclaim keeps its context, and posts nothing.
const hookMatcher = sourceStartup + "|" + sourceCompact + "|" + sourceClear

// hookFile is where the setup script writes the hook script, under the
// VM's home.
const hookFile = ".claude/rulo-hook.sh"

// legacyHookFile is where a setup script from before the rename wrote the
// hook script. A machine that ran one has it, the hooks in its settings
// that run it, and the hub's server under the old name: the setup takes
// all three away, since its merge only adds, and both hooks would
// otherwise run on every event and the session have the hub's tools under
// both names (ADR-0074).
//
// until 1.1 (ADR-0074)
const legacyHookFile = ".claude/spool-hook.sh"

// sentSuffix is the suffix of the file beside a transcript that holds how
// many of its lines a Stop post landed, and legacySentSuffix the one a
// hook script from before the rename kept: the count carries over, or the
// lines it counted would be posted again.
//
// until 1.1 (ADR-0074)
const (
	sentSuffix       = ".rulo-sent"
	legacySentSuffix = ".spool-sent"
)

// HookPreToolUse is the hook event of the add_repo guard.
const HookPreToolUse = "PreToolUse"

// remoteServer is the MCP server the CLI gives a session started from a
// GitHub repo: its tools act on the claude.ai account (runs M and M2 on
// #1180).
const remoteServer = "mcp__claude-code-remote__"

// AddRepoTool is the tool a session attaches another repo with, which
// the add_repo guard holds to the loop's repos (ADR-0061).
const AddRepoTool = remoteServer + "add_repo"

// deniedTools is the claude-code-remote tools a cloud loop's session is
// denied: every one runs M and M2 saw, and every one CLIs 2.1.330,
// 2.1.340, 2.1.345, 2.1.352, 2.1.355 and 2.1.358 list, but add_repo,
// register_repo_root and list_repos, which attaching the loop's repos
// needs. They create routines, sessions and environments that outlive a
// kill, read every session on the account, and ask for credentials and
// folders (ADR-0061).
// A tool a later CLI adds isn't denied until it is named here.
func deniedTools() []string {
	var denied []string
	for _, tool := range []string{
		"list_sessions", "get_session", "list_events", "list_triggers", "list_environments", "send_later",
		"send_message", "create_session", "archive_session", "create_trigger", "fire_trigger",
		"update_trigger", "delete_trigger", "check_repo_access",
		// listed by CLI 2.1.330 (#1715)
		"confirm_repository_trust", "create_environment", "get_environment", "get_event", "get_trigger",
		"interrupt_session", "list_computer_folders", "read_documentation", "request_computer_folder",
		"request_credential", "set_session_tags", "set_session_title", "subscribe_pr_activity",
		"switch_environment", "unarchive_session", "unsubscribe_pr_activity", "unwatch_url",
		"update_environment", "watch_url",
		// listed by CLI 2.1.340 (#1878)
		"resolve_project_session",
		// listed by CLI 2.1.352 (#1996)
		"offer_new_repository",
	} {
		denied = append(denied, remoteServer+tool)
	}
	return denied
}

// repoTools is the claude-code-remote tools deniedTools leaves open for
// attaching the loop's repos, which a loop with no repo is denied as
// well: a session started with no repo still has the server (#1712).
func repoTools() []string {
	return []string{AddRepoTool, remoteServer + "register_repo_root", remoteServer + "list_repos"}
}

// SetupScript is the setup script of every cloud loop's environment on a
// hub whose cloud listener's /mcp is at mcpURL (ADR-0061). The operator
// pastes it into each loop's environment; it runs once per machine, as
// root, before the session's first SessionStart. It connects the session
// to the hub and carries no secret: the loop's hub token is the
// environment's network secret, which the egress proxy adds to every
// request for the hub's host. It writes:
//   - the hub's cloud listener as the MCP server claude.HubMCPServer
//     in ~/.claude.json, sending the session's ID in SessionHeader;
//   - the hook script, the SessionStart, Stop and StopFailure hooks that
//     run it, the PreToolUse guard on AddRepoTool, the PreToolUse hook on
//     SendMessageTool that posts the file a call attaches (ADR-0073), and
//     the deny rules of deniedTools, in ~/.claude/settings.json.
//
// A file already there is merged into with python3, which the cloud image
// has, keeping what it holds: a list is joined, not replaced. One that
// isn't is written whole. What a setup script from before the rename
// wrote is taken away first (legacyHookFile).
//
// The hook script carries the script's own digest (ScriptDigest) and
// sends it with each SessionStart post, so the hub can tell an
// environment still running an older script (#1381).
func SetupScript(mcpURL string) (string, error) {
	template, err := setupTemplate(mcpURL)
	if err != nil {
		return "", err
	}
	return strings.Replace(template, scriptDigestBlank, templateDigest(template), 1), nil
}

// ScriptDigest is the digest SetupScript(mcpURL) carries: the SHA-256 of
// the script with the digest's own place blank, in hex. A hub upgrade
// that leaves the script's text as it was leaves its digest as it was
// (#1381).
func ScriptDigest(mcpURL string) (string, error) {
	template, err := setupTemplate(mcpURL)
	if err != nil {
		return "", err
	}
	return templateDigest(template), nil
}

// scriptDigestBlank holds the digest's place in the script's template,
// the same length as the digest, and appears in it once.
var scriptDigestBlank = strings.Repeat("0", sha256.Size*2)

func templateDigest(template string) string {
	sum := sha256.Sum256([]byte(template))
	return hex.EncodeToString(sum[:])
}

// setupTemplate is SetupScript's text with scriptDigestBlank in the
// digest's place.
func setupTemplate(mcpURL string) (string, error) {
	hooksURL, ok := strings.CutSuffix(mcpURL, "/mcp")
	if parsed, err := url.Parse(mcpURL); !ok || err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		return "", fmt.Errorf("cloud: a setup script needs the hub's /mcp address, not %q", mcpURL)
	}
	attachURL := hooksURL + AttachPath
	hooksURL += HooksPath
	userConfig, err := json.Marshal(map[string]any{"mcpServers": map[string]any{
		claude.HubMCPServer: map[string]any{
			"type":    "http",
			"url":     mcpURL,
			"headers": map[string]string{SessionHeader: "${CLAUDE_CODE_REMOTE_SESSION_ID}"},
		},
	}})
	if err != nil {
		return "", err
	}
	hookCommand := func(event string) []any {
		return []any{map[string]any{
			"type":    "command",
			"command": `sh "${HOME:-/root}/` + hookFile + `" ` + event,
		}}
	}
	settings, err := json.Marshal(map[string]any{
		"hooks": map[string]any{
			HookSessionStart: []any{map[string]any{"matcher": hookMatcher, "hooks": hookCommand(HookSessionStart)}},
			HookStop:         []any{map[string]any{"hooks": hookCommand(HookStop)}},
			HookStopFailure:  []any{map[string]any{"hooks": hookCommand(HookStopFailure)}},
			HookPreToolUse: []any{
				map[string]any{"matcher": AddRepoTool, "hooks": hookCommand(HookPreToolUse)},
				map[string]any{"matcher": SendMessageTool, "hooks": []any{map[string]any{
					"type":    "command",
					"command": `sh "${HOME:-/root}/` + hookFile + `" ` + hookAttach,
					"timeout": attachHookTimeout,
				}}},
			},
		},
		"permissions": map[string]any{"deny": deniedTools()},
	})
	if err != nil {
		return "", err
	}
	return `#!/bin/sh
# Rulo's setup for a cloud loop's environment (ADR-0061). It holds no
# secret: the loop's hub token is this environment's network secret.
set -e
home=${HOME:-/root}
mkdir -p "$home/.claude"
cat > "$home/` + hookFile + `" <<'RULO_HOOK'
` + hookScript(hooksURL, attachURL) + `RULO_HOOK
# A machine set up before the rename has the old hook script, the hooks
# that run it and the hub's server under the old name: they go, or both
# hooks would run and the session would have the hub's tools twice.
rm -f "$home/` + legacyHookFile + `"
if [ -s "$home/.claude.json" ] || [ -s "$home/.claude/settings.json" ]; then
  python3 -I -c '` + forgetLegacy + `' "$home/.claude.json" "$home/.claude/settings.json"
fi
# rulo_merge FILE merges the JSON object on its stdin into FILE's: each
# of its keys' entries is set. The JSON comes by a quoted heredoc, so the
# shell expands nothing in it, and is one line opening with "{", so it
# never ends the heredoc early.
rulo_merge() {
  if [ -s "$1" ]; then
    python3 -I -c '
import json, sys
path, merged = sys.argv[1], json.load(sys.stdin)
with open(path) as f:
    data = json.load(f)
for key, value in merged.items():
    entries = data.setdefault(key, {})
    for name, entry in value.items():
        kept = entries.get(name)
        if isinstance(kept, list) and isinstance(entry, list):
            entries[name] = kept + [item for item in entry if item not in kept]
        else:
            entries[name] = entry
with open(path, "w") as f:
    json.dump(data, f, indent=2)
' "$1"
  else
    cat > "$1"
  fi
}
rulo_merge "$home/.claude.json" <<'RULO_JSON'
` + string(userConfig) + `
RULO_JSON
rulo_merge "$home/.claude/settings.json" <<'RULO_JSON'
` + string(settings) + `
RULO_JSON
`, nil
}

// forgetLegacy is the python3 that takes what a setup script from before
// the rename wrote out of the files its arguments name, single-quoted in
// the setup script, so it holds no single quote: the hub's server under
// claude.LegacyHubMCPServer, and every hook that runs legacyHookFile,
// with a hook group left with none. A file that is missing or empty is
// passed over, and anything else in either is kept.
//
// until 1.1 (ADR-0074)
const forgetLegacy = `
import json, os, sys
old = "/` + legacyHookFile + `"
for path in sys.argv[1:]:
    if not os.path.isfile(path) or os.path.getsize(path) == 0:
        continue
    with open(path) as f:
        data = json.load(f)
    servers = data.get("mcpServers")
    if isinstance(servers, dict):
        servers.pop("` + claude.LegacyHubMCPServer + `", None)
    hooks = data.get("hooks")
    if isinstance(hooks, dict):
        for event, groups in hooks.items():
            if not isinstance(groups, list):
                continue
            kept = []
            for group in groups:
                if isinstance(group, dict) and isinstance(group.get("hooks"), list):
                    group["hooks"] = [hook for hook in group["hooks"]
                        if not (isinstance(hook, dict) and old in str(hook.get("command", "")))]
                    if not group["hooks"]:
                        continue
                kept.append(group)
            hooks[event] = kept
    with open(path, "w") as f:
        json.dump(data, f, indent=2)
`

// hookScript is the session's hook script. It prints nothing but the
// SessionStart answer's context, and exits 0 whatever happens, since a
// SessionStart hook's output is added to the model's context; the
// add_repo guard alone exits 2, to refuse the call.
//
// PreToolUse posts the call's hook input, its tool_input naming the repo,
// and the session's ID: a 204 lets the call go ahead, and anything else,
// an unreachable hub included, refuses it with the hub's reason.
//
// attach, send_message's PreToolUse, posts nothing for a call with no
// attach. For one with, python3 reads the call's input and checks the
// file it names, then copies the file and its name to fixed files in a
// directory of the call's own, so nothing the model wrote reaches a shell
// word or a curl argument (ADR-0073). curl posts them to attachURL with
// the hook's input, the session's ID in SessionHeader: a 204 lets the
// call go ahead, and anything else refuses it with the reason.
//
// SessionStart posts the hook's input and the session's ID. The answer's
// first line is the loop's connections as export lines, base64, which it
// appends to CLAUDE_ENV_FILE; the rest is the hook's output, the hub's
// prompt as context, which it prints (sessionStartAnswer). Stop, and
// StopFailure for a turn that ended on an error, posts the hook's input,
// the session's ID and the transcript's lines after the last ones a post
// landed, and records how far it got only once the hub took them. curl
// tries a lost post again; one the hub refused, or that stayed lost, is
// sent again with the next turn's.
func hookScript(hooksURL, attachURL string) string {
	return `#!/bin/sh
# Rulo's hooks for this loop (ADR-0061): sh, sed, base64 and curl, and
# grep and python3 for a file a send attaches (ADR-0073).
url=` + shellQuote(hooksURL) + `
# the digest of the setup script that wrote this file (#1381)
digest=` + scriptDigestBlank + `
# A lost post is tried again and a refused one is not: --retry covers
# timeouts, 408, 429 and 5xx, never the hub's 400 or 409.
retry="--retry 4 --retry-connrefused --retry-max-time 30"
if [ "$1" = ` + hookAttach + ` ]; then
  # A file the send attaches goes to the hub ahead of the call, which
  # goes ahead only if the hub keeps it. Exit 2 refuses the call, with
  # stderr as the reason the model reads.
  refuse() { echo "Rulo refused this file: $1" >&2; exit 2; }
  guard=$(mktemp -d) || refuse "no room to copy it"
  trap 'rm -rf "$guard"' EXIT
  cat > "$guard/hook"
  # a call that names no attach goes ahead without python3: its input
  # holds no "attach" key
  grep -q '"attach"' "$guard/hook" || exit 0
  command -v python3 >/dev/null || refuse "this machine has no python3 to read it with"
  python3 -I -c '` + attachCheck + `' "$guard" ` + fmt.Sprint(attach.MaxSize) + `
  case $? in
  0) ;;
  3) exit 0 ;;
  2) exit 2 ;;
  *) refuse "the file can't be read" ;;
  esac
  [ -n "$CLAUDE_CODE_REMOTE_SESSION_ID" ] || refuse "the session has no ID to name"
  code=$(curl -s -o "$guard/answer" -w '%{http_code}' --retry 2 --retry-connrefused --max-time ` + fmt.Sprint(attachCurlTimeout) + ` -H "` + SessionHeader + `: $CLAUDE_CODE_REMOTE_SESSION_ID" -F "hook=<$guard/hook" -F "name=<$guard/name" -F "file=@$guard/file" ` + shellQuote(attachURL) + ` 2>/dev/null)
  [ "$code" = 204 ] && exit 0
  [ -n "$code" ] && [ "$code" != 000 ] || refuse "the hub can't be reached"
  refuse "$(head -c 300 "$guard/answer")"
fi
if [ "$1" = ` + HookPreToolUse + ` ]; then
  # The add_repo guard: the call goes ahead only if the hub takes the
  # repo, so a guard that can't ask it refuses. Exit 2 refuses the call,
  # with stderr as the reason the model reads.
  refuse() { echo "Rulo refused this add_repo: $1" >&2; exit 2; }
  [ -n "$CLAUDE_CODE_REMOTE_SESSION_ID" ] || refuse "the session has no ID to name"
  guard=$(mktemp -d) || refuse "no room to ask the hub"
  trap 'rm -rf "$guard"' EXIT
  cat > "$guard/hook"
  code=$(curl -s -o "$guard/answer" -w '%{http_code}' $retry -F "hook=<$guard/hook" --form-string "session=$CLAUDE_CODE_REMOTE_SESSION_ID" "$url" 2>/dev/null)
  [ "$code" = 204 ] && exit 0
  [ -n "$code" ] && [ "$code" != 000 ] || refuse "the hub can't be reached"
  refuse "$(head -c 300 "$guard/answer")"
fi
[ -n "$CLAUDE_CODE_REMOTE_SESSION_ID" ] || exit 0
tmp=$(mktemp -d) || exit 0
trap 'rm -rf "$tmp"' EXIT
cat > "$tmp/hook"
case "$1" in
` + HookSessionStart + `)
  # the connections are written only once the answer all came: a refusal
  # never truncates the env file or puts an error page in it
  curl -sf -o "$tmp/answer" $retry -F "hook=<$tmp/hook" --form-string "session=$CLAUDE_CODE_REMOTE_SESSION_ID" --form-string "script=$digest" "$url" >/dev/null 2>&1 || exit 0
  if head -n 1 "$tmp/answer" | base64 -d > "$tmp/env" 2>/dev/null && [ -s "$tmp/env" ] && [ -n "$CLAUDE_ENV_FILE" ]; then
    cat "$tmp/env" >> "$CLAUDE_ENV_FILE" 2>/dev/null
  fi
  tail -n +2 "$tmp/answer"
  ;;
` + HookStop + `|` + HookStopFailure + `)
  t=$(sed -n 's/.*"transcript_path" *: *"\([^"]*\)".*/\1/p' "$tmp/hook")
  [ -f "$t" ] || t=/dev/null
  # a count the hook script before the rename kept carries over
  sent=$(cat "$t` + sentSuffix + `" 2>/dev/null || cat "$t` + legacySentSuffix + `" 2>/dev/null) || sent=0
  total=$(wc -l < "$t")
  [ "$sent" -le "$total" ] 2>/dev/null || sent=0
  tail -n "+$((sent + 1))" "$t" | head -n "$((total - sent))" > "$tmp/lines"
  curl -sf -o /dev/null $retry -F "hook=<$tmp/hook" --form-string "session=$CLAUDE_CODE_REMOTE_SESSION_ID" -F "lines=<$tmp/lines" "$url" >/dev/null 2>&1 &&
    echo "$total" > "$t` + sentSuffix + `"
  ;;
esac
exit 0
`
}

// sessionStartAnswer is the answer to a SessionStart post the hub takes:
// exports, the loop's connections as export lines, as one base64 line,
// empty for a post after a compaction or a /clear, whose env file keeps
// them; then the hook's output, which adds prompt to the session's
// context (ADR-0061).
func sessionStartAnswer(exports []byte, prompt string) ([]byte, error) {
	output, err := json.Marshal(map[string]any{
		"hookSpecificOutput": map[string]string{"hookEventName": HookSessionStart, "additionalContext": prompt},
	})
	if err != nil {
		return nil, err
	}
	answer := base64.StdEncoding.EncodeToString(exports) + "\n"
	return append([]byte(answer), append(output, '\n')...), nil
}

// attachCheck is the python3 of send_message's hook, single-quoted in the
// hook script, so it holds no single quote. It reads the hook's input
// from the directory its first argument names, and exits 3 for a call
// that attaches nothing. For one that does, it resolves the path against
// the input's cwd with symlinks followed, and refuses, exiting 2 with the
// reason on stderr, a file outside the working directory and $HOME, one
// in the CLI's configuration under $HOME, where the VM's session
// credentials are, one that isn't a regular file, and one over the limit
// its second argument gives. It then copies the file and its base name
// to fixed files beside the input (ADR-0073).
const attachCheck = `
import json, os, stat, sys
guard, limit = sys.argv[1], int(sys.argv[2])
def refuse(reason):
    sys.stderr.write("Rulo refused this file: " + reason + "\n")
    sys.exit(2)
try:
    with open(os.path.join(guard, "hook")) as f:
        hook = json.load(f)
    given = (hook.get("tool_input") or {}).get("attach") or ""
    cwd = hook.get("cwd") or os.getcwd()
except Exception:
    refuse("the call can not be read")
if not isinstance(given, str) or not given.strip():
    sys.exit(3)
given = given.strip()
if not isinstance(cwd, str):
    cwd = os.getcwd()
home = os.path.realpath(os.environ.get("HOME") or "/root")
path = os.path.realpath(os.path.join(cwd, os.path.expanduser(given)))
def under(root):
    return path == root or path.startswith(root.rstrip("/") + "/")
if not (under(os.path.realpath(cwd)) or under(home)):
    refuse(given + " is outside your working directory and your home; attach a file inside them")
if under(home) and path != home:
    top = os.path.relpath(path, home).split(os.sep)[0]
    if top.startswith(".claude") or top == ".config":
        refuse(given + " is in the CLI configuration, which is never sent")
try:
    info = os.lstat(path)
except FileNotFoundError:
    refuse("there is no file at " + given)
except OSError:
    refuse(given + " can not be read")
if not stat.S_ISREG(info.st_mode):
    refuse(given + " is not a regular file; attach one file")
if info.st_size > limit:
    refuse(given + " is over the %d MB limit" % (limit >> 20))
try:
    with open(path, "rb") as source, open(os.path.join(guard, "file"), "wb") as copy:
        data = source.read(limit + 1)
        if len(data) > limit:
            refuse(given + " is over the %d MB limit" % (limit >> 20))
        copy.write(data)
    with open(os.path.join(guard, "name"), "w") as name:
        name.write(os.path.basename(given))
except OSError:
    refuse(given + " can not be read")
`
