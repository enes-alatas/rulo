#!/usr/bin/env bash
# Exercises what scripts/bridge-measure.sh can be shown doing without a
# scratch repository, systemd or docker (#1791): it refuses an owner or a tag
# that isn't one, and its one-line patch of v0.9.0 passes on the tag's own
# source and refuses a checkout that differs by anything more.
#
# The rest, the install, the upgrade and the rename, runs only in the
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

if [ "$failures" -gt 0 ]; then
	echo "bridge-measure-test: $failures failed"
	exit 1
fi
echo "bridge-measure-test: all passed"
