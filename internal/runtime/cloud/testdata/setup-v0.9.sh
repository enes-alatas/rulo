#!/bin/sh
# Spool's setup for a cloud loop's environment (ADR-0061). It holds no
# secret: the loop's hub token is this environment's network secret.
set -e
home=${HOME:-/root}
mkdir -p "$home/.claude"
cat > "$home/.claude/spool-hook.sh" <<'SPOOL_HOOK'
#!/bin/sh
# Spool's hooks for this loop (ADR-0061): sh, sed, base64 and curl, and
# grep and python3 for a file a send attaches (ADR-0073).
url='https://hub.example.test/hooks'
# the digest of the setup script that wrote this file (#1381)
digest=20372504c453741b5d4abd2999dae3ea498663350924881e91560c567a69fcc3
# A lost post is tried again and a refused one is not: --retry covers
# timeouts, 408, 429 and 5xx, never the hub's 400 or 409.
retry="--retry 4 --retry-connrefused --retry-max-time 30"
if [ "$1" = attach ]; then
  # A file the send attaches goes to the hub ahead of the call, which
  # goes ahead only if the hub keeps it. Exit 2 refuses the call, with
  # stderr as the reason the model reads.
  refuse() { echo "Spool refused this file: $1" >&2; exit 2; }
  guard=$(mktemp -d) || refuse "no room to copy it"
  trap 'rm -rf "$guard"' EXIT
  cat > "$guard/hook"
  # a call that names no attach goes ahead without python3: its input
  # holds no "attach" key
  grep -q '"attach"' "$guard/hook" || exit 0
  command -v python3 >/dev/null || refuse "this machine has no python3 to read it with"
  python3 -I -c '
import json, os, stat, sys
guard, limit = sys.argv[1], int(sys.argv[2])
def refuse(reason):
    sys.stderr.write("Spool refused this file: " + reason + "\n")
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
' "$guard" 20971520
  case $? in
  0) ;;
  3) exit 0 ;;
  2) exit 2 ;;
  *) refuse "the file can't be read" ;;
  esac
  [ -n "$CLAUDE_CODE_REMOTE_SESSION_ID" ] || refuse "the session has no ID to name"
  code=$(curl -s -o "$guard/answer" -w '%{http_code}' --retry 2 --retry-connrefused --max-time 150 -H "X-Spool-Session: $CLAUDE_CODE_REMOTE_SESSION_ID" -F "hook=<$guard/hook" -F "name=<$guard/name" -F "file=@$guard/file" 'https://hub.example.test/hooks/attach' 2>/dev/null)
  [ "$code" = 204 ] && exit 0
  [ -n "$code" ] && [ "$code" != 000 ] || refuse "the hub can't be reached"
  refuse "$(head -c 300 "$guard/answer")"
fi
if [ "$1" = PreToolUse ]; then
  # The add_repo guard: the call goes ahead only if the hub takes the
  # repo, so a guard that can't ask it refuses. Exit 2 refuses the call,
  # with stderr as the reason the model reads.
  refuse() { echo "Spool refused this add_repo: $1" >&2; exit 2; }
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
SessionStart)
  # the connections are written only once the answer all came: a refusal
  # never truncates the env file or puts an error page in it
  curl -sf -o "$tmp/answer" $retry -F "hook=<$tmp/hook" --form-string "session=$CLAUDE_CODE_REMOTE_SESSION_ID" --form-string "script=$digest" "$url" >/dev/null 2>&1 || exit 0
  if head -n 1 "$tmp/answer" | base64 -d > "$tmp/env" 2>/dev/null && [ -s "$tmp/env" ] && [ -n "$CLAUDE_ENV_FILE" ]; then
    cat "$tmp/env" >> "$CLAUDE_ENV_FILE" 2>/dev/null
  fi
  tail -n +2 "$tmp/answer"
  ;;
Stop|StopFailure)
  t=$(sed -n 's/.*"transcript_path" *: *"\([^"]*\)".*/\1/p' "$tmp/hook")
  [ -f "$t" ] || t=/dev/null
  sent=$(cat "$t.spool-sent" 2>/dev/null) || sent=0
  total=$(wc -l < "$t")
  [ "$sent" -le "$total" ] 2>/dev/null || sent=0
  tail -n "+$((sent + 1))" "$t" | head -n "$((total - sent))" > "$tmp/lines"
  curl -sf -o /dev/null $retry -F "hook=<$tmp/hook" --form-string "session=$CLAUDE_CODE_REMOTE_SESSION_ID" -F "lines=<$tmp/lines" "$url" >/dev/null 2>&1 &&
    echo "$total" > "$t.spool-sent"
  ;;
esac
exit 0
SPOOL_HOOK
# spool_merge FILE merges the JSON object on its stdin into FILE's: each
# of its keys' entries is set. The JSON comes by a quoted heredoc, so the
# shell expands nothing in it, and is one line opening with "{", so it
# never ends the heredoc early.
spool_merge() {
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
spool_merge "$home/.claude.json" <<'SPOOL_JSON'
{"mcpServers":{"spool":{"headers":{"X-Spool-Session":"${CLAUDE_CODE_REMOTE_SESSION_ID}"},"type":"http","url":"https://hub.example.test/mcp"}}}
SPOOL_JSON
spool_merge "$home/.claude/settings.json" <<'SPOOL_JSON'
{"hooks":{"PreToolUse":[{"hooks":[{"command":"sh \"${HOME:-/root}/.claude/spool-hook.sh\" PreToolUse","type":"command"}],"matcher":"mcp__claude-code-remote__add_repo"},{"hooks":[{"command":"sh \"${HOME:-/root}/.claude/spool-hook.sh\" attach","timeout":180,"type":"command"}],"matcher":"mcp__spool__send_message"}],"SessionStart":[{"hooks":[{"command":"sh \"${HOME:-/root}/.claude/spool-hook.sh\" SessionStart","type":"command"}],"matcher":"startup|compact|clear"}],"Stop":[{"hooks":[{"command":"sh \"${HOME:-/root}/.claude/spool-hook.sh\" Stop","type":"command"}]}],"StopFailure":[{"hooks":[{"command":"sh \"${HOME:-/root}/.claude/spool-hook.sh\" StopFailure","type":"command"}]}]},"permissions":{"deny":["mcp__claude-code-remote__list_sessions","mcp__claude-code-remote__get_session","mcp__claude-code-remote__list_events","mcp__claude-code-remote__list_triggers","mcp__claude-code-remote__list_environments","mcp__claude-code-remote__send_later","mcp__claude-code-remote__send_message","mcp__claude-code-remote__create_session","mcp__claude-code-remote__archive_session","mcp__claude-code-remote__create_trigger","mcp__claude-code-remote__fire_trigger","mcp__claude-code-remote__update_trigger","mcp__claude-code-remote__delete_trigger","mcp__claude-code-remote__check_repo_access","mcp__claude-code-remote__confirm_repository_trust","mcp__claude-code-remote__create_environment","mcp__claude-code-remote__get_environment","mcp__claude-code-remote__get_event","mcp__claude-code-remote__get_trigger","mcp__claude-code-remote__interrupt_session","mcp__claude-code-remote__list_computer_folders","mcp__claude-code-remote__read_documentation","mcp__claude-code-remote__request_computer_folder","mcp__claude-code-remote__request_credential","mcp__claude-code-remote__set_session_tags","mcp__claude-code-remote__set_session_title","mcp__claude-code-remote__subscribe_pr_activity","mcp__claude-code-remote__switch_environment","mcp__claude-code-remote__unarchive_session","mcp__claude-code-remote__unsubscribe_pr_activity","mcp__claude-code-remote__unwatch_url","mcp__claude-code-remote__update_environment","mcp__claude-code-remote__watch_url"]}}
SPOOL_JSON
