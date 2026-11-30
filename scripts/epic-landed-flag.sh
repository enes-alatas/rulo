#!/usr/bin/env bash
# The issue-guards step that flags an epic whose children have all landed
# (#1775). Epics 1289 and 1499 stayed open after their last child closed,
# because seeing it meant counting sub-issues by hand. An open `epic` with
# at least one sub-issue, every one of them closed, gets `needs-closing`
# and one comment, for the product owner to close it with a note saying
# where the work landed. An epic with no children is not flagged: it has
# not been split yet. The label comes off once a child is open again, or
# the epic is closed.
#
# It sweeps every epic rather than judging the event's issue, so its job
# can run one at a time in a single concurrency group: two children of one
# epic closing together would otherwise both find it unflagged and both
# post the comment. A run GitHub drops from that group's queue loses
# nothing, since the run that replaces it sweeps the same epics. The sweep
# also catches a child attached with no event on the epic. Children are
# read from GitHub's sub-issues list, so a "Part of" line with no native
# link counts for nothing (CONVENTIONS.md, #228).
#
# The comment is fixed text: nothing of the epic or its children is echoed.
# It is posted once, the first time the label goes on; a marker finds it.
#
# Usage (the workflow sets GH_TOKEN):
#   GITHUB_REPOSITORY=o/r epic-landed-flag.sh
set -euo pipefail

repo=${GITHUB_REPOSITORY:?}
summary=${GITHUB_STEP_SUMMARY:-/dev/null}
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
marker='<!-- spool:needs-closing -->'

# Each list is read into a file before any write, so a failed read fails
# the step under set -e rather than reading as "no epics" or "no children".
gh api "repos/$repo/issues?labels=epic&state=open&per_page=100" --paginate \
	--jq '.[] | select(.pull_request | not) | "\(.number) \(any(.labels[]; .name == "needs-closing"))"' > "$work/open"
gh api "repos/$repo/issues?labels=epic,needs-closing&state=closed&per_page=100" --paginate \
	--jq '.[] | select(.pull_request | not) | .number' > "$work/closed"

unflag() { # epic flagged why
	if [ "$2" = true ]; then
		gh issue edit "$1" -R "$repo" --remove-label needs-closing
		echo "Epic #$1 $3 — cleared \`needs-closing\`." >> "$summary"
	else
		echo "Epic #$1 $3 — nothing to do." >> "$summary"
	fi
}

while read -r -u 3 epic || [ -n "$epic" ]; do
	[ -n "$epic" ] || continue
	unflag "$epic" true "is closed"
done 3< "$work/closed"

while read -r -u 3 epic flagged || [ -n "$epic" ]; do
	[ -n "$epic" ] || continue
	gh api "repos/$repo/issues/$epic/sub_issues" --paginate --jq '.[].state' > "$work/states"
	total=$(grep -c . "$work/states" || true)
	open=$(grep -cx open "$work/states" || true)
	if [ "$total" -eq 0 ]; then
		unflag "$epic" "$flagged" "has no child issues yet"
		continue
	fi
	if [ "$open" -gt 0 ]; then
		unflag "$epic" "$flagged" "has $open of $total child issues open"
		continue
	fi
	if [ "$flagged" = true ]; then
		echo "Epic #$epic has all $total child issues closed, and is flagged already." >> "$summary"
		continue
	fi
	ours=$(gh api "repos/$repo/issues/$epic/comments" --paginate \
		--jq ".[] | select(.user.login == \"github-actions[bot]\") | .body")
	told=$(grep -cF -- "$marker" <<<"$ours" || true)
	gh issue edit "$epic" -R "$repo" --add-label needs-closing
	if [ "$told" -eq 0 ]; then
		{
			echo "$marker"
			echo "Every child issue of this epic is closed, so it's labelled \`needs-closing\`. The product owner closes it, with a note saying where the work landed: the pull requests, or the release that carries them. A pull request never closes an epic."
			echo
			echo "If work is still missing, file it as a child issue of this one, and the label comes off by itself once that child is open."
			echo
			echo '— Spool maintainers'
			echo
			echo '<sub>Posted automatically by the <code>issue-guards</code> workflow (.github/workflows/secret-redact.yml).</sub>'
		} > "$work/note.md"
		gh issue comment "$epic" -R "$repo" --body-file "$work/note.md"
	fi
	echo "Epic #$epic has all $total child issues closed — flagged \`needs-closing\`." >> "$summary"
done 3< "$work/open"
