#!/usr/bin/env bash
# Exercises scripts/epic-close.sh against fixture PR bodies (#1775).
#
# The refusals are a PR closing an epic, in each phrasing GitHub reads as
# closing; the passes are the shape an epic child's PR takes ("Part of" the
# epic, closing the child) and the words that only look like a keyword.
set -uo pipefail

cd "$(dirname "$0")/.."
root=$(pwd)
failures=0
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

fail() { printf 'FAIL %s\n' "$1"; failures=$((failures + 1)); }
pass() { printf 'ok   %s\n' "$1"; }

# The issue lookup, stubbed: #1499 is an epic, #500 an API failure, and
# every other number is a child or anything else.
cat >"$work/lookup" <<'STUB'
#!/usr/bin/env bash
case ${!#} in
1499) echo epic ;;
500) echo 'gh: Server Error (HTTP 500)' >&2; exit 1 ;;
*) echo other ;;
esac
STUB
chmod +x "$work/lookup"
export EPIC_CLOSE_LOOKUP="$work/lookup"
export GITHUB_REPOSITORY=enes-alatas/spool

# name, want (pass, refuse or error), linked numbers; body on stdin.
check() {
	local name=$1 want=$2 out status
	cat >"$work/body"
	printf '%s' "$3" >"$work/linked"
	out=$(bash "$root/scripts/epic-close.sh" "$work/body" "$work/linked" 2>&1)
	status=$?
	if [ "$want" = pass ] && [ "$status" -ne 0 ]; then
		fail "$name: want pass, got: $out"
	elif [ "$want" = refuse ] && { [ "$status" -ne 1 ] || ! grep -q "#1499, which is an epic" <<<"$out"; }; then
		fail "$name: want a refusal naming #1499, got status $status: $out"
	elif [ "$want" = error ] && { [ "$status" -ne 1 ] || ! grep -q "Re-run the check" <<<"$out"; }; then
		fail "$name: want an API error, got status $status: $out"
	else
		pass "$name"
	fi
}

check closes-the-epic refuse "" <<'EOF'
## Issue

Closes #1499
EOF

check part-of-the-epic-closes-a-child pass "" <<'EOF'
## Issue

Closes #1500
Part of #1499
EOF

check part-of-the-epic-alone pass "" <<'EOF'
Part of #1499
EOF

check lower-case-fixes refuse "" <<'EOF'
fixes #1499
EOF

check resolved-with-a-colon refuse "" <<'EOF'
Resolved: #1499
EOF

check a-second-keyword-mid-line refuse "" <<'EOF'
Closes #1500, closes #1499
EOF

check negation-still-closes refuse "" <<'EOF'
This does not close #1499; its last child is still open.
EOF

check this-repo-by-name refuse "" <<'EOF'
Closes enes-alatas/spool#1499
EOF

check this-repo-by-url refuse "" <<'EOF'
Closes https://github.com/enes-alatas/spool/issues/1499
EOF

check another-repo pass "" <<'EOF'
Closes someone/else#1499
EOF

check in-a-template-comment pass "" <<'EOF'
<!-- Closes #1499 is what not to write -->
Closes #1500
EOF

check a-word-that-only-starts-like-one pass "" <<'EOF'
Closest to #1499, and the fixture #1499 too.
EOF

check linked-from-the-sidebar refuse "1499" <<'EOF'
Closes #1500
EOF

check linked-child-only pass $'1500\n' <<'EOF'
Part of #1499
EOF

check closes-nothing pass "" <<'EOF'
A docs-only change; it closes no issue.
EOF

check lookup-fails error "" <<'EOF'
Closes #500
EOF

if bash "$root/scripts/epic-close.sh" "$work/none" 2>/dev/null; [ $? -eq 2 ]; then
	pass "a usage error exits 2"
else
	fail "a usage error exits 2"
fi

if [ "$failures" -gt 0 ]; then
	echo "$failures epic-close check(s) failed"
	exit 1
fi
echo "all cases pass"
