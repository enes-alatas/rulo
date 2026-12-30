#!/usr/bin/env bash
# Measures the upgrade bridge (ADR-0074 section 2, #1791): a v0.9.0 hub,
# installed as that release's docs say, upgrades with its own
# `spool upgrade` to a release candidate published in a scratch repository
# named like the real one, and the run records what came through.
#
#   scripts/bridge-measure.sh publish <scratch-owner> <tag>
#       pushes this checkout's HEAD as the scratch repository's main, and
#       <tag> on it, so the scratch copy of release.yml builds, signs and
#       publishes the candidate; waits for that run. BRIDGE_TOKEN is a token
#       for <scratch-owner>/spool only.
#   scripts/bridge-measure.sh measure <scratch-owner> <tag> [stray]
#       on a fresh runner, as a user with sudo and docker: installs v0.9.0,
#       swaps in the one-line-patched v0.9.0 (below), seeds a docker loop and
#       a backup, runs `sudo spool upgrade <tag>`, and checks the old
#       upgrader's steps and what came through. GH_TOKEN signs gh in for
#       the attestation check. [stray] is the data directory the upgrade
#       meets (#1886): none (the default), unowned (a rulo.db beside
#       spool.db that the hub's user can't write) or empty (a writable,
#       empty rulo.db beside it).
#   scripts/bridge-measure.sh rename <scratch-owner> <tag>
#       renames the scratch repository to rulo, records whether
#       `gh attestation verify --repo` passes under each name and whether the
#       old API path still answers, and always renames it back. BRIDGE_TOKEN
#       does the renames, GH_TOKEN the verifies.
#   scripts/bridge-measure.sh patch <scratch-owner> <tag> <dir>
#       the measure's one-line patch alone, on a v0.9.0 checkout at <dir>:
#       what scripts/bridge-measure-test.sh runs.
#
# The v0.9.0 under test: v0.9.0's upgrader names enes-alatas/spool in a
# constant, with no flag to change it, so it can only reach the real
# repository. The binary measured is built from the v0.9.0 tag with that one
# constant pointing at the scratch repository, and the run refuses to go on
# unless the source differs from the tag by exactly that line (operator's
# decision on #1791). Everything else, the release's own helpers, scripts and
# images included, is v0.9.0 as published.
#
# Nothing here prints a credential: the hub's stdout is discarded by its unit,
# the operator token is read into a variable and masked, and the backup stays
# on the runner. Each check prints `bridge: PASS <name>` or
# `bridge: FAIL <name>`, and the script exits 1 when any FAIL was printed.
# The rename's anonymous API check can also print `bridge: NOT MEASURED <name>`,
# which fails nothing: the runner's shared quota was spent, so it has no answer.
set -euo pipefail

usage='usage: bridge-measure.sh publish|rename <scratch-owner> <tag>, measure <scratch-owner> <tag> [none|unowned|empty], or patch <scratch-owner> <tag> <dir>'
phase=${1:?$usage}
owner=${2:?$usage}
tag=${3:?$usage}
[[ $owner =~ ^[A-Za-z0-9-]+$ ]] || { echo "bridge: '$owner' is not an owner name" >&2; exit 2; }
[[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] || { echo "bridge: '$tag' is not a release tag" >&2; exit 2; }
scratch=$owner/spool
from=v0.9.0 # the release every hub that takes the bridge runs
stray=none
if [ "$phase" = measure ]; then
	stray=${4:-none}
	case $stray in none | unowned | empty) ;; *) echo "bridge: '$stray' is not none, unowned or empty" >&2; exit 2 ;; esac
fi
# What a hub, its upgrade and its backup say when a data directory holds
# both databases, under the rule issue 1885 records in ADR-0074. Only this
# counts as a refusal: the crash loop of 2026-12-08 named both files too, in
# its "passed over" line, and was none.
refusal='holds two hub databases, rulo.db and spool.db'

failed=0
# a phase's scratch directory, global so its EXIT trap still finds it
# after the phase's function has returned
work=""
pass() { echo "bridge: PASS $*"; }
fail() { echo "bridge: FAIL $*"; failed=1; }
die() { echo "bridge: $*" >&2; exit 1; }
summary() { [ -z "${GITHUB_STEP_SUMMARY:-}" ] || echo "$*" >> "$GITHUB_STEP_SUMMARY"; }

# git with BRIDGE_TOKEN as its credential for github.com, never in a URL or
# an argument a log could show.
scratch_git() {
	GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=credential.helper \
		GIT_CONFIG_VALUE_0='!f() { echo username=x-access-token; echo "password=$BRIDGE_TOKEN"; }; f' \
		git "$@"
}

publish() {
	: "${BRIDGE_TOKEN:?BRIDGE_TOKEN, a token for $scratch, is needed}"
	local sha run
	sha=$(git rev-parse HEAD)
	# A tag already in the scratch repository (a re-dispatch after the
	# private-image gate) must be this commit, or the run would measure an
	# older candidate than the one it names.
	local have
	if have=$(GH_TOKEN=$BRIDGE_TOKEN gh api "repos/$scratch/commits/$tag" --jq .sha 2> /dev/null) && [ -n "$have" ]; then
		[ "$have" = "$sha" ] || die "$scratch has $tag at $have, but this run is at $sha: dispatch a new tag, or from $have"
		echo "bridge: $scratch already has $tag at $sha"
	fi
	summary "### The candidate"$'\n\n'"$tag, at commit $sha"$'\n'
	if GH_TOKEN=$BRIDGE_TOKEN gh release view "$tag" -R "$scratch" > /dev/null 2>&1; then
		echo "bridge: $scratch already has the release $tag"
		return
	fi
	if ! GH_TOKEN=$BRIDGE_TOKEN gh api "repos/$scratch/git/ref/tags/$tag" > /dev/null 2>&1; then
		scratch_git push --force "https://github.com/$scratch.git" "$sha:refs/heads/main"
		scratch_git push "https://github.com/$scratch.git" "$sha:refs/tags/$tag"
	fi
	# the push fires the scratch copy's release workflow; find its run
	release_run() {
		for _ in $(seq 60); do
			run=$(GH_TOKEN=$BRIDGE_TOKEN gh run list -R "$scratch" -w release --json databaseId,headBranch \
				--jq ".[] | select(.headBranch == \"$tag\") | .databaseId" | head -1)
			[ -z "$run" ] || return 0
			sleep 5
		done
		return 1
	}
	if ! release_run; then
		# A tag pushed seconds after the scratch repository's first push of
		# its workflows can start no run (#1874): push it once more, now
		# that they are registered.
		echo "bridge: no release run started for $tag; pushing the tag again"
		scratch_git push --delete "https://github.com/$scratch.git" "refs/tags/$tag"
		scratch_git push "https://github.com/$scratch.git" "$sha:refs/tags/$tag"
		release_run || die "no release run started in $scratch for $tag"
	fi
	# The scratch copy carries every workflow; only release is wanted there,
	# so the scheduled ones (advisories, ci-health, ...) are switched off
	# rather than left filing issues in it on their own.
	GH_TOKEN=$BRIDGE_TOKEN gh workflow list -R "$scratch" --json name,path,state \
		--jq '.[] | select(.state == "active" and .path != ".github/workflows/release.yml") | .path' |
		while read -r path; do
			GH_TOKEN=$BRIDGE_TOKEN gh workflow disable "$(basename "$path")" -R "$scratch" > /dev/null || true
		done
	echo "bridge: watching https://github.com/$scratch/actions/runs/$run"
	if ! GH_TOKEN=$BRIDGE_TOKEN gh run watch "$run" -R "$scratch" --exit-status --interval 30 > /dev/null; then
		echo "::error::the candidate's release run failed: https://github.com/$scratch/actions/runs/$run"
		echo "bridge: on a first run this is the gate that refuses private images: make the" \
			"$owner packages spool-workstation, spool-egress, rulo-workstation and rulo-egress" \
			"public, re-run the failed jobs there, then dispatch this again" >&2
		exit 1
	fi
	echo "bridge: $scratch published $tag"
}

# --- measure ---------------------------------------------------------------

data=/home/spool/.spool
bin=/opt/spool/bin/spool
listen=127.0.0.1:8080

api() { # method path [json]
	local args=(-fsS -X "$1" -H "Authorization: Bearer $token" "http://$listen$2")
	[ $# -lt 3 ] || args+=(-H 'Content-Type: application/json' --data "$3")
	curl "${args[@]}"
}

has_message() { # the message sent before the upgrade is in the loop's control-room conversation
	api GET "/api/loops/bridge/conversation?limit=100" |
		jq -e '[.. | .text? | strings] | any(. == "sent before the upgrade")' > /dev/null
}

wait_version() { # the tag /api/version must name
	for _ in $(seq 60); do
		if [ "$(curl -fsS "http://$listen/api/version" 2> /dev/null | jq -r .version)" = "$1" ]; then
			return 0
		fi
		sleep 2
	done
	return 1
}

# patch_source DIR points the upgrader in DIR, a checkout of v0.9.0, at the
# scratch repository, prints the diff, and refuses unless that is the one
# line: the whole of what the binary under test may differ by.
patch_source() {
	local dir=$1
	sed -i "s|^\(\tupgradeRepo *= \)\"enes-alatas/spool\"$|\1\"$scratch\"|" "$dir/cmd/spool/upgrade.go"
	if [ "$(git -C "$dir" diff --numstat)" != $'1\t1\tcmd/spool/upgrade.go' ] ||
		! git -C "$dir" diff -U0 | grep -qxF "+	upgradeRepo        = \"$scratch\"" ||
		[ -n "$(git -C "$dir" status --porcelain --untracked-files=all | grep -v '^ M cmd/spool/upgrade.go$')" ]; then
		git -C "$dir" status --short >&2
		die "the patch is not the one line it must be"
	fi
	git -C "$dir" diff -U0
}

measure() {
	local arch rel patched loop_id ws marker out backup data_file keys_file
	[ "$(uname -s)" = Linux ] || die "Linux only"
	case $(uname -m) in x86_64) arch=amd64 ;; aarch64) arch=arm64 ;; *) die "no archive for $(uname -m)" ;; esac
	if id spool > /dev/null 2>&1 || [ -e /opt/spool ] || [ -e /etc/systemd/system/spool.service ]; then
		die "this host has a hub on it already; run on a fresh runner"
	fi
	work=$(mktemp -d)
	trap 'rm -rf "$work"' EXIT

	# 1. v0.9.0 from its release, as its From a release page says, into the
	#    layout its Run it as a service page names
	rel=spool_${from}_linux_$arch
	(
		cd "$work"
		base=https://github.com/enes-alatas/spool/releases/download/$from
		curl -fsSLO "$base/$rel.tar.gz" -O "$base/SHA256SUMS"
		grep " $rel.tar.gz\$" SHA256SUMS | sha256sum -c
		gh attestation verify "$rel.tar.gz" --repo enes-alatas/spool > /dev/null
		tar -xzf "$rel.tar.gz"
	)
	sudo install -d /opt/spool/bin
	sudo install -m 755 "$work/$rel"/spool* /opt/spool/bin/
	"$bin" images > "$work/images.sh"
	sh "$work/images.sh"
	pass "v0.9.0 installed from its release, checksum and attestation checked"

	# 2. the one-line patch: v0.9.0's source, its upgrader pointed at the
	#    scratch repository, and nothing else
	git fetch --quiet --depth 1 origin "refs/tags/$from:refs/tags/$from"
	git worktree add --quiet --detach "$work/src" "$from"
	patch_source "$work/src" | tee "$work/patch.diff"
	summary "### The v0.9.0 under test"$'\n\n```diff\n'"$(cat "$work/patch.diff")"$'\n```\n'
	pass "the v0.9.0 under test differs from the tag by the one upgradeRepo line"
	local images commit built
	# v0.9.0 prints each image on a pull line and again on a tag line: the
	# pull lines, in order, are the workstation and the egress image
	images=$(sed -n 's/^docker pull \(ghcr[^ ]*@sha256:[0-9a-f]*\)$/\1/p' "$work/images.sh")
	[ "$(wc -l <<< "$images")" = 2 ] || die "v0.9.0's images printed no workstation and egress pair"
	commit=$(git -C "$work/src" rev-parse "$from^{commit}")
	# as v0.9.0's release-build.sh stamps it: the commit's time, in UTC
	built=$(date -u -d "@$(git -C "$work/src" log -1 --format=%ct "$from")" +%Y-%m-%dT%H:%M:%SZ)
	(
		cd "$work/src"
		CGO_ENABLED=0 go build -trimpath -o "$work/spool" -ldflags "-X main.buildVersion=$from \
			-X main.buildCommit=$commit -X main.buildTime=$built \
			-X main.releaseWorkstationImage=$(sed -n 1p <<< "$images") \
			-X main.releaseEgressImage=$(sed -n 2p <<< "$images")" ./cmd/spool
	)
	sudo install -m 755 "$work/spool" "$bin"
	[ "$("$bin" --version | cut -d' ' -f1-2)" = "spool $from" ] || die "the patched build doesn't print spool $from"
	diff <("$bin" images 2> /dev/null) "$work/images.sh" > /dev/null ||
		die "the patched build's images differ from published v0.9.0's"
	pass "the v0.9.0 under test embeds the published v0.9.0's images"

	# 3. the hub's user, the backup scripts and the unit, as v0.9.0's pages say
	sudo useradd --system --create-home --home-dir /home/spool --shell /usr/sbin/nologin spool
	sudo usermod -aG docker spool
	sudo install -d -m 700 /var/backups/spool
	sudo install -m 755 "$work/$rel/scripts/spool-backup.sh" "$work/$rel/scripts/spool-restore.sh" /usr/local/sbin/
	git -C "$work/src" show "$from:site/content/run-a-hub/service.md" |
		awk '/^```ini$/ { on = 1; next } on && /^```$/ { exit } on' |
		sudo tee /etc/systemd/system/spool.service > /dev/null
	grep -q '^ExecStart=/opt/spool/bin/spool ' /etc/systemd/system/spool.service || die "no unit in v0.9.0's service page"
	sudo systemctl daemon-reload
	sudo systemctl enable --now spool
	wait_version "$from" || { sudo journalctl -u spool -n 50 --no-pager; die "the v0.9.0 hub never answered"; }
	token=$(sudo -u spool "$bin" token --data-dir "$data")
	echo "::add-mask::$token"
	pass "the v0.9.0 hub runs under its unit"

	# 4. a docker loop with a workstation and something in its home, a
	#    message, and a backup. The loop has no Claude sign-in, so it never
	#    runs a turn; powering its workstation on provisions it all the same.
	api POST /api/loops '{"name":"bridge","mission":"the upgrade bridge measurement","runtime":"docker","tick_interval_sec":3600}' > /dev/null
	loop_id=$(api GET /api/loops/bridge | jq -r .id)
	api POST /api/loops/bridge/workstation/poweron > /dev/null || true
	ws=spool-ws-$loop_id
	for _ in $(seq 60); do docker volume inspect "$ws" > /dev/null 2>&1 && break; sleep 2; done
	docker volume inspect "$ws" > /dev/null 2>&1 || die "v0.9.0 provisioned no workstation volume $ws"
	marker=bridge-$RANDOM$RANDOM
	docker run --rm --pull=never --network none -v "$ws:/home/loop" --entrypoint sh spool-workstation \
		-c "echo $marker > /home/loop/bridge-marker"
	api POST /api/loops/bridge/message '{"author":"bridge","text":"sent before the upgrade"}' > /dev/null
	# A loop with no Claude sign-in never wakes, so the message waits in its
	# control-room conversation and never becomes an envelope event (#1874)
	has_message || die "v0.9.0 kept no message sent to the loop"
	pass "a docker loop with workstation volume $ws, a marker in its home and a message"
	sudo systemctl stop spool
	sudo /usr/local/sbin/spool-backup.sh --data-dir "$data" --out /var/backups/spool > "$work/backup.out"
	sudo systemctl start spool
	wait_version "$from" || die "the v0.9.0 hub didn't come back after its backup"
	pass "a backup by v0.9.0's own script: $(sudo ls /var/backups/spool | tr '\n' ' ')"

	# 4b. a data directory that is not pristine (#1885, #1886): a rulo.db
	#     beside the fleet's spool.db, which v0.9.0 never looks at. unowned
	#     is the operator's hub of 2026-12-08: root's, readable, not
	#     writable by the hub. empty is the worse one: writable, so a hub
	#     that takes it starts clean on an empty fleet.
	case $stray in
	unowned) sudo install -o root -g root -m 644 /dev/null "$data/rulo.db" ;;
	empty) sudo install -o spool -g spool -m 600 /dev/null "$data/rulo.db" ;;
	esac
	[ "$stray" = none ] || pass "a stray rulo.db ($stray) beside spool.db: $(sudo ls -l "$data/rulo.db")"
	summary "### The data directory"$'\n\n'"stray database: $stray"$'\n'

	# 5. the upgrade, by the hub's own upgrader, gh signed in for check 4
	# the upgrader runs gh as SUDO_USER, whose environment sudo drops, so
	# the login has to be gh's own stored one
	env -u GH_TOKEN gh auth login --with-token <<< "$GH_TOKEN"
	local since upgraded=0
	since=$(date +%s)
	if sudo "$bin" upgrade "$tag" > "$work/upgrade.out" 2>&1; then
		upgraded=1
		pass "sudo spool upgrade $tag exited 0"
	elif [ "$stray" = none ]; then
		fail "sudo spool upgrade $tag exited non-zero"
	else
		echo "bridge: sudo spool upgrade $tag exited non-zero; a refusal is checked below"
	fi
	cat "$work/upgrade.out"
	summary "### \`sudo spool upgrade $tag\`"$'\n\n```\n'"$(cat "$work/upgrade.out")"$'\n```\n'

	# 6. what came through, each of the old upgrader's checks by name; or,
	#    with a stray database, the refusal and the rollback
	if [ "$upgraded" = 0 ] && [ "$stray" != none ]; then
		refused "$since"
	else
		upgraded_checks
	fi
	[ "$(api GET /api/loops/bridge | jq -r .id)" = "$loop_id" ] && pass "the loop came through with its id" || fail "the loop is gone"
	has_message && pass "the message sent before the upgrade is in the loop's conversation" ||
		fail "the loop's conversation lost the message"
	[ -n "$(sudo find /var/backups/spool -name 'spool-data-*' ! -newer "$work/backup.out")" ] &&
		pass "the backup taken before the upgrade is still there" || fail "the backup taken before the upgrade is gone"

	summary "### Checks"$'\n'
	return 0
}

# refused SINCE: with a stray database the upgrade may fail, but only as a
# refusal: the hub, the upgrade's pre-flight or the backup said the data
# directory holds both databases, and v0.9.0 runs again on the fleet's own,
# whether the upgrade stopped at its pre-flight or rolled back. A hub that
# crashed on the stray file, as on 2026-12-08, fails here.
refused() {
	local log
	log=$({ cat "$work/upgrade.out"; sudo journalctl -u spool --since "@$1" --no-pager -o cat; } 2> /dev/null || true)
	grep -qF -- "$refusal" <<< "$log" &&
		pass "refused: $refusal" ||
		fail "the upgrade failed, and nothing said: $refusal"
	wait_version "$from" && systemctl is-active --quiet spool &&
		pass "v0.9.0 runs again: the unit is active and /api/version names $from" ||
		fail "v0.9.0 is not back: /api/version does not name $from"
}

# upgraded_checks: the old upgrader's checks by name, after an upgrade that
# exited 0
upgraded_checks() {
	local out
	out=$("$bin" --version)
	[ "$(cut -d' ' -f1-2 <<< "$out")" = "spool $tag" ] && pass "check 3: the installed build prints spool $tag" ||
		fail "check 3: the installed build prints '$out'"
	grep -qxF "spool upgrade: the release's attestation verifies" "$work/upgrade.out" &&
		pass "check 4: the attestation was verified against $scratch" || fail "check 4: no verified attestation in the upgrade's output"
	wait_version "$tag" && pass "check 5: the unit restarted and /api/version names $tag" || fail "check 5: /api/version never named $tag"
	[ "$(curl -fsS "http://$listen/api/version" | jq -r .name)" = spool ] && pass "the hub answers to spool" ||
		fail "the hub's /api/version name is not spool"
	grep -q '^ExecStart=/opt/spool/bin/spool ' /etc/systemd/system/spool.service && pass "the unit is the operator's, unchanged" ||
		fail "the unit's ExecStart changed"
	local ref
	for name in workstation egress; do
		ref=$(docker image inspect "spool-$name" --format '{{join .RepoDigests " "}}' 2> /dev/null || true)
		grep -q "ghcr.io/$owner/spool-$name@sha256:" <<< "$ref" &&
			pass "check 6: spool-$name is the candidate's ghcr.io/$owner/spool-$name" ||
			fail "check 6: spool-$name is not the candidate's image ($ref)"
		docker image inspect "spool-$name:spool-previous" > /dev/null 2>&1 &&
			pass "spool-$name:spool-previous is kept for a rollback" || fail "no spool-$name:spool-previous"
	done
	backup=$(grep -o '/var/backups/spool/spool-data-[^ ]*\.tar\.gz' "$work/upgrade.out" | tail -1 || true)
	data_file=$(sudo find /var/backups/spool -name 'spool-data-*.tar.gz' -newer "$work/backup.out" | head -1)
	keys_file=$(sudo find /var/backups/spool -name 'spool-keys-*' -newer "$work/backup.out" | head -1)
	[ -n "$data_file" ] && [ -n "$keys_file" ] &&
		pass "check 7: the upgrade's backup, by the target's script, is named spool-data-* and spool-keys-* (${backup:-$data_file})" ||
		fail "check 7: the upgrade left no spool-data-*/spool-keys-* backup"
	api POST /api/loops/bridge/workstation/poweron > /dev/null || true
	local moved=rulo-ws-$loop_id got=""
	for _ in $(seq 60); do
		got=$(docker run --rm --pull=never --network none -v "$moved:/home/loop:ro" --entrypoint cat spool-workstation /home/loop/bridge-marker 2> /dev/null || true)
		[ "$got" != "$marker" ] || break
		sleep 2
	done
	[ "$got" = "$marker" ] && pass "the workstation's home moved to $moved with its contents" ||
		fail "the home in $moved does not hold the marker written before the upgrade"
}

# --- rename ----------------------------------------------------------------

rename() {
	: "${BRIDGE_TOKEN:?BRIDGE_TOKEN is needed to rename $scratch}"
	local arch archive
	work=$(mktemp -d)
	case $(uname -m) in x86_64) arch=amd64 ;; aarch64) arch=arm64 ;; esac
	archive=spool_${tag}_linux_$arch.tar.gz
	curl -fsSL -o "$work/$archive" "https://github.com/$scratch/releases/download/$tag/$archive"
	trap 'GH_TOKEN=$BRIDGE_TOKEN gh api -X PATCH "repos/$owner/rulo" -f name=spool > /dev/null 2>&1 && echo "bridge: renamed back to $scratch"; rm -rf "$work"' EXIT
	GH_TOKEN=$BRIDGE_TOKEN gh api -X PATCH "repos/$scratch" -f name=rulo > /dev/null
	echo "bridge: renamed $scratch to $owner/rulo"
	sleep 10
	local unmeasured=75 # what a check returns when it could get no answer
	measured() { # name, command...
		local name=$1 got=0
		shift
		"$@" > "$work/out" 2>&1 || got=$?
		if [ "$got" = 0 ]; then
			pass "$name"
			summary "- passes: $name"
		elif [ "$got" = "$unmeasured" ]; then
			echo "bridge: NOT MEASURED $name: the runner's shared anonymous API quota is spent"
			summary "- not measured, the runner's shared anonymous API quota is spent: $name"
		else
			fail "$name"
			tail -8 "$work/out" | sed 's/^/bridge:   /'
			summary "- fails: $name"$'\n\n```\n'"$(tail -8 "$work/out")"$'\n```'
		fi
	}
	summary "### After the rename to $owner/rulo"$'\n'
	measured "gh attestation verify --repo $scratch (the name a v0.9 upgrader passes)" \
		gh attestation verify "$work/$archive" --repo "$scratch"
	# A release signed before the rename names the old repository in its
	# certificate, so the new name refuses it: anything after the rename
	# verifies such a release under the old name (ADR-0074; the upgrader's
	# attestedRepos tries both). Run 3 measured it (#1791).
	refuses() { ! "$@"; }
	measured "gh attestation verify --repo $owner/rulo refuses a release signed before the rename" \
		refuses gh attestation verify "$work/$archive" --repo "$owner/rulo"
	# what each answer was, so a failure names its cause: a redirect that
	# never came, or the anonymous rate limit runners share (#1875)
	latest() { # curl args...
		local code
		code=$(curl -sSL -o /dev/null -D "$work/latest.h" -w '%{http_code}' "$@" \
			"https://api.github.com/repos/$scratch/releases/latest")
		grep -iE '^(HTTP/|location:|x-ratelimit-remaining:)' "$work/latest.h" | tr -d '\r'
		[ "$code" = 200 ]
	}
	# Runners share an address, so its anonymous quota is often spent before
	# this asks. That refusal says nothing about the redirect, which the
	# signed-in check measures on a quota of its own.
	latest_anonymous() {
		! latest || return 0
		# the last answer's headers: a redirect's own come before them
		tr -d '\r' < "$work/latest.h" | awk '
			/^HTTP\// { status = $2; left = "" }
			tolower($1) == "x-ratelimit-remaining:" { left = $2 }
			END { exit !((status == 403 || status == 429) && left == "0") }' || return 1
		return "$unmeasured"
	}
	measured "the API's latest release under the old name answers, by redirect, anonymously as v0.9 asks" latest_anonymous
	measured "the API's latest release under the old name answers, by redirect, signed in" \
		latest -H "Authorization: Bearer $GH_TOKEN"
	measured "the archive downloads under the old name, by redirect" \
		curl -fsSL -o /dev/null "https://github.com/$scratch/releases/download/$tag/$archive"
}

case $phase in
publish) publish ;;
patch) patch_source "${4:?patch takes a v0.9.0 checkout}" ;;
measure) measure ;;
rename) rename ;;
*) echo "$usage" >&2; exit 2 ;;
esac
exit "$failed"
