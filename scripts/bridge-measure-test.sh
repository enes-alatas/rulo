#!/usr/bin/env bash
# Exercises what scripts/bridge-measure.sh can be shown doing without a
# scratch repository, systemd or docker (#1791): it refuses an owner or a tag
# that isn't one, and its one-line patch of v0.9.0 passes on the tag's own
# source and refuses a checkout that differs by anything more. The rename runs
# against a stand-in curl and gh, for what it makes of each API answer.
#
# The rest, the install, the upgrade and the real rename, runs only in the
# dispatched bridge-measure workflow, which is new and so cannot be
# dispatched before it lands (CONVENTIONS.md, "Proving an event-driven
# workflow").
set -uo pipefail

cd "$(dirname "$0")/.."
bridge=$(pwd)/scripts/bridge-measure.sh
failures=0
work=$(mktemp -d)
trap 'git worktree remove --force "$work/src" > /dev/null 2>&1; rm -rf "$work"' EXIT

fail() { printf 'FAIL %s\n' "$1"; failures=$((failures + 1)); }
pass() { printf 'ok   %s\n' "$1"; }

refused() { # name, the exit status wanted, args...
	local name=$1 want=$2 got=0
	shift 2
	bash "$bridge" "$@" > /dev/null 2>&1 || got=$?
	if [ "$got" = "$want" ]; then pass "$name"; else fail "$name (exit $got, want $want)"; fi
}
refused 'an owner that is no owner name is refused' 2 publish 'a/b' v1.0.0-rc.1
refused 'an owner carrying shell is refused' 2 publish 'x;id' v1.0.0-rc.1
refused 'a tag that is no release tag is refused' 2 publish rulo-bridge-scratch 'v1.0.0 rc'
refused 'a tag carrying shell is refused' 2 publish rulo-bridge-scratch 'v1.0.0-rc.1$(id)'
refused 'an unknown phase is refused' 2 unpublish rulo-bridge-scratch v1.0.0-rc.1
refused 'a stray case that is no case is refused' 2 measure rulo-bridge-scratch v1.0.0-rc.1 'unowned;id'

if ! git rev-parse --verify --quiet 'v0.9.0^{commit}' > /dev/null; then
	git fetch --quiet --depth 1 origin 'refs/tags/v0.9.0:refs/tags/v0.9.0' 2> /dev/null
fi
if ! git worktree add --quiet --detach "$work/src" v0.9.0 2> /dev/null; then
	fail 'a checkout of v0.9.0 to patch (no tag v0.9.0 here)'
else
	if diff=$(bash "$bridge" patch rulo-bridge-scratch v1.0.0-rc.1 "$work/src" 2> /dev/null) &&
		grep -qxF '+	upgradeRepo        = "rulo-bridge-scratch/spool"' <<< "$diff" &&
		grep -qxF -- '-	upgradeRepo        = "enes-alatas/spool"' <<< "$diff"; then
		pass "v0.9.0's own source takes the one-line patch, and prints it"
	else
		fail "v0.9.0's own source takes the one-line patch, and prints it"
	fi

	git -C "$work/src" checkout --quiet -- .
	echo '// more' >> "$work/src/cmd/spool/upgrade.go"
	refused 'a checkout already changed in upgrade.go is refused' 1 patch rulo-bridge-scratch v1.0.0-rc.1 "$work/src"

	git -C "$work/src" checkout --quiet -- .
	echo '// more' >> "$work/src/cmd/spool/main.go"
	refused 'a checkout changed in another file is refused' 1 patch rulo-bridge-scratch v1.0.0-rc.1 "$work/src"

	git -C "$work/src" checkout --quiet -- .
	touch "$work/src/cmd/spool/extra.go"
	refused 'a checkout with a file added is refused' 1 patch rulo-bridge-scratch v1.0.0-rc.1 "$work/src"
	rm -f "$work/src/cmd/spool/extra.go"
fi

# The rename phase, with GitHub's answers to the latest-release request set
# per case: $ANON for the anonymous one, $SIGNED for the signed-in one, each
# "<status> <x-ratelimit-remaining>". Both come after a redirect, unless
# $DIRECT is set: a spent quota refuses the first request, before any.
mkdir "$work/bin"
cat > "$work/bin/curl" << 'EOF'
#!/usr/bin/env bash
answer=$ANON headers=""
while [ $# -gt 0 ]; do
	case $1 in
	-D) headers=$2; shift ;;
	Authorization:*) answer=$SIGNED ;;
	https://api.github.com/*) api=1 ;;
	esac
	shift
done
[ -n "${api:-}" ] || exit 0
read -r status left <<< "$answer"
{
	[ -n "${DIRECT:-}" ] || printf 'HTTP/2 301 \r\nx-ratelimit-remaining: %s\r\n\r\n' "${REDIRECT_LEFT:-9}"
	printf 'HTTP/2 %s \r\nX-RateLimit-Remaining: %s\r\n\r\n' "$status" "$left"
} > "$headers"
printf '%s' "$status"
EOF
# verify refuses the new name, as GitHub does; everything else gh is asked passes
cat > "$work/bin/gh" << 'EOF'
#!/usr/bin/env bash
case "$*" in *"--repo rulo-bridge-scratch/rulo") exit 1 ;; esac
EOF
printf '#!/bin/sh\n' > "$work/bin/sleep"
chmod +x "$work/bin/"*

renamed() { # name, exit status wanted, a line wanted in the output, anonymous answer, signed-in answer
	local name=$1 want=$2 line=$3 got=0 out
	out=$(ANON=$4 SIGNED=$5 PATH="$work/bin:$PATH" BRIDGE_TOKEN=synthetic GH_TOKEN=synthetic GITHUB_STEP_SUMMARY='' \
		bash "$bridge" rename rulo-bridge-scratch v1.0.0-rc.1 2>&1) || got=$?
	if [ "$got" = "$want" ] && grep -qF "$line" <<< "$out"; then
		pass "$name"
	else
		fail "$name (exit $got, want $want)"
		sed 's/^/     /' <<< "$out"
	fi
}
anon="the API's latest release under the old name answers, by redirect, anonymously as v0.9 asks"
signed="the API's latest release under the old name answers, by redirect, signed in"
renamed 'a rename whose requests all answer passes' 0 "PASS $anon" '200 59' '200 4999'
renamed 'a spent anonymous quota (403) is not measured, and fails nothing' 0 "NOT MEASURED $anon" '403 0' '200 4999'
DIRECT=1 renamed 'a spent anonymous quota refused before any redirect is not measured' 0 "NOT MEASURED $anon" '403 0' '200 4999'
renamed 'a spent anonymous quota (429) is not measured, and fails nothing' 0 "NOT MEASURED $anon" '429 0' '200 4999'
renamed 'an anonymous 403 with quota left fails' 1 "FAIL $anon" '403 12' '200 4999'
REDIRECT_LEFT=0 renamed "an anonymous 403 fails when only the redirect's quota reads 0" 1 "FAIL $anon" '403 12' '200 4999'
renamed 'an anonymous 404 on the last of the quota fails' 1 "FAIL $anon" '404 0' '200 4999'
renamed 'a signed-in request with its quota spent fails' 1 "FAIL $signed" '403 0' '403 0'

if [ "$failures" -gt 0 ]; then
	echo "bridge-measure-test: $failures failed"
	exit 1
fi
echo "bridge-measure-test: all passed"
