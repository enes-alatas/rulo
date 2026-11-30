#!/usr/bin/env bash
# A pull request never closes an epic (#1775). An epic is delivered by its
# child issues and closed by the product owner once they have landed, with
# a note saying where the work went; a PR names the epic with `Part of #n`
# and closes a child.
#
#   bash scripts/epic-close.sh <body-file> [<linked-file>]
#
# The issues a PR would close are the union of two lists:
#   - the closing keywords in its body, outside an HTML comment: close,
#     closes, closed, fix, fixes, fixed, resolve, resolves or resolved, any
#     case, an optional colon, then `#n`, `owner/repo#n` for this repository,
#     or this repository's issue URL. GitHub reads the keyword whatever
#     comes before it, so "does not close #n" closes #n and is flagged too;
#   - <linked-file>, the numbers GitHub itself lists as the PR's closing
#     references, one per line, which the workflow reads through GraphQL.
#     That also catches an issue linked from the PR's sidebar, which the body
#     never names.
#
# Checking #n runs $EPIC_CLOSE_LOOKUP with the number as its last argument.
# It prints `epic` or `other` (a pull request or a missing issue is `other`)
# and fails when it cannot tell; it defaults to issue_type below, and the
# test stubs it.
#
# Exit 0 when no epic is closed, 1 naming each one that is, 2 on a usage
# error.
set -uo pipefail

repo=${GITHUB_REPOSITORY:-${GH_REPO:-}}

# One REST read, which the workflow's `issues: read` grant covers. 404 and
# 410 (deleted) mean no such issue, so nothing to close.
issue_type() {
	local out
	if out=$(gh api "repos/{owner}/{repo}/issues/$1" \
		--jq 'if any(.labels[]; .name == "epic") then "epic" else "other" end' 2>&1); then
		echo "$out"
	elif grep -qE 'HTTP 4(04|10)' <<<"$out"; then
		echo other
	else
		echo "$out" >&2
		return 1
	fi
}

if [ "$#" -lt 1 ] || [ "$#" -gt 2 ] || [ ! -f "$1" ] || { [ "$#" -eq 2 ] && [ ! -f "$2" ]; }; then
	echo "usage: bash scripts/epic-close.sh <body-file> [<linked-file>]" >&2
	exit 2
fi
body_file=$1
linked_file=${2:-/dev/null}

# The refs a keyword reaches: `#n`, `owner/repo#n` or an issue URL, kept
# only when they name this repository (or name none, as `#n` doesn't).
said=$(perl -0pe 's/<!--.*?-->//gs' "$body_file" | REPO="$repo" perl -ne '
	my $repo = lc($ENV{REPO} // "");
	while (/\b(?:close[sd]?|fix(?:e[sd])?|resolve[sd]?)\b:?\s+(?:https?:\/\/github\.com\/([\w.-]+\/[\w.-]+)\/issues\/|([\w.-]+\/[\w.-]+)?#)(\d+)\b/gi) {
		my $named = lc($1 // $2 // "");
		print "$3\n" if $named eq "" || $repo eq "" || $named eq $repo;
	}
')
numbers=$( { printf '%s\n' "$said"; grep -E '^[0-9]+$' "$linked_file" || true; } | grep . | sort -un)

if [ -z "$numbers" ]; then
	echo "epic-close: the PR closes no issue; nothing to check."
	exit 0
fi

lookup=${EPIC_CLOSE_LOOKUP:-issue_type}
epics=()
for number in $numbers; do
	if ! kind=$($lookup "$number"); then
		echo "epic-close: could not look up #$number; the API failed, not the PR body. Re-run the check." >&2
		exit 1
	fi
	[ "$kind" = epic ] && epics+=("$number")
done

if [ "${#epics[@]}" -eq 0 ]; then
	echo "epic-close: the PR closes no epic (#${numbers//$'\n'/, #})."
	exit 0
fi
for number in "${epics[@]}"; do
	echo "epic-close: this PR would close #$number, which is an epic." >&2
done
echo "  An epic is closed by the product owner once its children have landed, never by a PR." >&2
echo "  Say 'Part of #n' for the epic, and 'Closes #<child>' for the child issue this PR delivers." >&2
exit 1
