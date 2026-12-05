#!/usr/bin/env bash
# Self-test for scripts/epic-landed-flag.sh (#1775), with a stub `gh`, run
# under `bash -e` the way Actions runs a `run:` block. Each case is a repo
# of epics: the open ones, the closed ones still flagged, and each open
# epic's child states.
set -uo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
fails=0
stub=$(mktemp -d)
trap 'rm -rf "$stub"' EXIT

# The stub answers the reads from files, standing in for their --jq: the
# open-epics list prints "<number> <flagged>" per line, the closed list a
# number per line, a sub-issues read one state per line from
# states.<number>, and the comments read one body per line. It reads
# nothing from stdin, and records whether it was handed any.
cat > "$stub/gh" <<'STUB'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "$CALLS"
[ -t 0 ] || { [ -n "$(timeout 0.1 cat 2>/dev/null)" ] && echo "stdin read by: $*" >> "$STDIN"; }
case "$*" in
*state=open*) cat "$DIR/open" ;;
*state=closed*) cat "$DIR/closed" ;;
api\ repos/o/r/issues/*/sub_issues*)
	n=$*; n=${n#api repos/o/r/issues/}; n=${n%%/*}
	[ "$(cat "$DIR/states.$n")" = FAIL ] && exit 1
	cat "$DIR/states.$n" ;;
api\ repos/o/r/issues/*/comments*) cat "$DIR/comments" ;;
*--body-file*) cat "${@: -1}" >> "$DIR/note" ;;
esac
STUB
chmod +x "$stub/gh"

# step: label open-list closed-list told-before want-exit want-writes; set
# each open epic's states with states <number> <states> first.
states() { printf '%s' "$2" > "$stub/states.$1"; }
step() {
	local got=0 calls
	printf '%s' "$2" > "$stub/open"
	printf '%s' "$3" > "$stub/closed"
	if [ "$4" = 1 ]; then echo '<!-- spool:needs-closing -->' > "$stub/comments"; else : > "$stub/comments"; fi
	: > "$stub/calls"
	: > "$stub/note"
	: > "$stub/stdin"
	PATH="$stub:$PATH" CALLS="$stub/calls" DIR="$stub" STDIN="$stub/stdin" \
		GITHUB_REPOSITORY=o/r bash -e scripts/epic-landed-flag.sh >/dev/null 2>&1 </dev/null || got=$?
	calls=$(grep -v '^api ' "$stub/calls" | sed 's/--body-file .*/--body-file/' | paste -sd'|' - | sed 's/|/ | /g')
	if [ "$got" -ne "$5" ] || [ "$calls" != "$6" ]; then
		echo "FAIL $1: exit $got, writes \"$calls\"; want $5, \"$6\""
		fails=$((fails + 1))
	else
		echo "ok   $1"
	fi
	rm -f "$stub"/states.*
}
nl=$'\n'
flag() { echo "issue edit $1 -R o/r --add-label needs-closing"; }
tell() { echo "$(flag "$1") | issue comment $1 -R o/r --body-file"; }
unflag() { echo "issue edit $1 -R o/r --remove-label needs-closing"; }

states 7 "closed${nl}closed"
step "an epic whose children are all closed is flagged and told" "7 false" "" 0 0 "$(tell 7)"
if ! grep -qxF '<!-- spool:needs-closing -->' "$stub/note" || ! grep -qF 'where the work landed' "$stub/note" ||
	! grep -qxF '— Rulo maintainers' "$stub/note"; then
	echo "FAIL the comment carries its marker, asks for the note and signs it"
	fails=$((fails + 1))
else
	echo "ok   the comment says what to do"
fi
states 7 "closed${nl}open"
step "an epic with a child open is not flagged" "7 false" "" 0 0 ""
states 7 ""
step "an epic with no children is not flagged" "7 false" "" 0 0 ""
states 7 "closed"
step "flagged already, nothing" "7 true" "" 0 0 ""
states 7 "closed"
step "told before, the label alone" "7 false" "" 1 0 "$(flag 7)"
states 7 "closed${nl}open"
step "a child open again clears the flag" "7 true" "" 0 0 "$(unflag 7)"
states 7 ""
step "an epic whose children were all detached loses the flag" "7 true" "" 0 0 "$(unflag 7)"
step "a closed epic loses the flag" "" "9" 0 0 "$(unflag 9)"
step "no epics, nothing" "" "" 0 0 ""
# Two children of one epic closing at once run one sweep after the other
# in the job's concurrency group; the second finds the label and is quiet.
states 7 "closed${nl}closed"
step "the first of two sweeps flags the epic" "7 false" "" 0 0 "$(tell 7)"
states 7 "closed${nl}closed"
step "the second finds it flagged and writes nothing" "7 true" "" 1 0 ""
# A sweep judges every epic, so a run dropped from the queue loses nothing.
states 7 "closed"
states 8 "open"
states 11 "closed"
step "every open epic is judged in one sweep" "7 false${nl}8 true${nl}11 true" "9" 0 0 \
	"$(unflag 9) | $(tell 7) | $(unflag 8)"
states 7 "closed"
states 8 "FAIL"
step "a failed children read fails the step" "7 true${nl}8 false" "" 0 1 ""
if [ -s "$stub/stdin" ]; then
	echo "FAIL a gh call was handed the loop's input: $(head -1 "$stub/stdin")"
	fails=$((fails + 1))
fi

[ "$fails" -eq 0 ] || { echo "$fails case(s) failed"; exit 1; }
echo "all cases pass"
