#!/usr/bin/env bash
# Restores what the backup script wrote, as rulo-backup.sh or, before the
# rename, spool-backup.sh, into a new data directory and fresh workstation
# volumes (#708). Installed as /usr/local/sbin/rulo-restore.sh; it keeps its
# name in the repository until 1.1 (ADR-0074).
#
#   rulo-restore.sh --data rulo-data-<ts>.tar.gz
#                   [--volumes rulo-volumes-<ts>.tar.gz]
#                   [--keys rulo-keys-<ts>.tar]
#                   [--data-dir DIR] [--image IMAGE] [--no-volumes]
#
# It reads the spool-* files of a backup taken before the rename the same
# way, for good (ADR-0074). It never overwrites: the data directory must be
# missing or empty, and no volume the backup names may exist yet. Every
# check runs before anything is written, so a refusal leaves the host as it
# was. To restore over a broken hub, move its data directory aside, then
# remove each volume the refusal names together with the workstation
# container that mounts it, which holds it in use even when stopped:
# `docker rm -f` the container, then `docker volume rm` the volume. The hub
# provisions the container again at the loop's next wake.
#
# Without --keys the hub starts only if its database was never sealed. A
# sealed one refuses to start until hub.key is back, or until the hub is
# started once with --forget-secrets, which revokes connections, unbinds
# bots and clears the setup-token so they can be entered again (ADR-0046). A
# missing operator-token is minted afresh at the next start.
set -euo pipefail

# Messages carry the name it was run as, like the backup's (ADR-0074).
# until 1.1 (ADR-0074)
case ${0##*/} in
spool-*) prefix=spool ;;
*) prefix=rulo ;;
esac
me=$prefix-restore

# The data directory: RULO_DATA_DIR, then SPOOL_DATA_DIR, then ~/.rulo, or
# ~/.spool when only that one exists, as the hub picks it (ADR-0074). A
# system unit sets no HOME (#1601), so the default needs one.
# until 1.1 (ADR-0074)
data_dir=${RULO_DATA_DIR:-${SPOOL_DATA_DIR:-}}
if [ -z "$data_dir" ] && [ -n "${HOME:-}" ]; then
	data_dir=$HOME/.rulo
	[ -d "$data_dir" ] || [ ! -d "$HOME/.spool" ] || data_dir=$HOME/.spool
fi
archive=
volumes_file=
keys=
image=
volumes=1

usage() { sed -n '7,10p' "$0" | sed 's/^# \{0,1\}//' >&2; exit 2; }
die() { printf '%s: %s\n' "$me" "$1" >&2; exit 1; }

while [ $# -gt 0 ]; do
	case $1 in
	--data) archive=${2:?}; shift 2 ;;
	--volumes) volumes_file=${2:?}; shift 2 ;;
	--keys) keys=${2:?}; shift 2 ;;
	--data-dir) data_dir=${2:?}; shift 2 ;;
	--image) image=${2:?}; shift 2 ;;
	--no-volumes) volumes=0; shift ;;
	-h | --help) usage ;;
	*) printf '%s: unknown argument %s\n' "$me" "$1" >&2; usage ;;
	esac
done

[ -n "$archive" ] || usage
[ -n "$data_dir" ] || die "no --data-dir, and no HOME to default it from"
[ -f "$archive" ] || die "no such file: $archive"
[ -z "$volumes_file" ] || [ -f "$volumes_file" ] || die "no such file: $volumes_file"
[ -z "$keys" ] || [ -f "$keys" ] || die "no such file: $keys"
if [ -e "$data_dir" ] && [ -n "$(ls -A "$data_dir")" ]; then
	die "$data_dir is not empty; restore into a new directory, or move this one aside first"
fi

umask 077
# Staged beside the target, not in /tmp: volumes can run to gigabytes, and
# /tmp is RAM on many hosts.
parent=$(dirname "$data_dir")
mkdir -p "$parent"
stage=$(mktemp -d "$parent/.$me.XXXXXX")
trap 'rm -rf "$stage"' EXIT
# unpack writes a gzip file out: through pigz, faster, where it is
# installed, or gzip otherwise (#948).
unpack() {
	if command -v pigz >/dev/null 2>&1; then pigz -dc "$1"; else gzip -dc "$1"; fi
}
unpack "$archive" | tar -C "$stage" -xf -
[ "$(cat "$stage/FORMAT" 2>/dev/null)" = 1 ] || die "$archive is not a backup archive this script reads"

if [ -n "$keys" ]; then
	mkdir "$stage/keys"
	tar -C "$stage/keys" -xf "$keys"
	for f in "$stage"/keys/*; do
		case ${f##*/} in hub.key | operator-token) ;; *) die "$keys holds ${f##*/}, not only hub.key and operator-token" ;; esac
	done
fi

# The manifest names the volumes to restore. A backup from before #948 holds
# them in the data file, each a tar of its own; a later one, in a volumes
# file, as directories, which one container unpacks in a single pass.
manifest=$stage/manifest.tsv
if [ -n "$volumes_file" ]; then
	[ "$volumes" = 1 ] || die "--volumes and --no-volumes contradict each other"
	[ ! -s "$manifest" ] || die "$archive holds its volumes itself; restore it without --volumes"
	mkdir "$stage/vmeta"
	# Stop at the first match of each name, not read gigabytes past it.
	# GNU tar spells it --occurrence=1, the BSD tar macOS ships -q (#1314).
	# Options go before the names, where BSD tar reads them (#1312).
	first=--occurrence=1
	if tar --version 2>/dev/null | grep -q bsdtar; then first=-q; fi
	tar -C "$stage/vmeta" -xzf "$volumes_file" "$first" FORMAT manifest.tsv 2>/dev/null || true
	[ "$(cat "$stage/vmeta/FORMAT" 2>/dev/null)" = volumes-1 ] || die "$volumes_file is not a backup volumes file"
	manifest=$stage/vmeta/manifest.tsv
fi

if [ "$volumes" = 1 ] && [ -s "$manifest" ]; then
	docker info >/dev/null 2>&1 ||
		die "docker is not reachable; the backup holds workstation volumes (pass --no-volumes to skip them)"
	# The local workstation image writes the volumes: the one built under
	# this script's name, or the other name's when only that one is here.
	if [ -z "$image" ]; then
		image=$prefix-workstation
		# until 1.1 (ADR-0074)
		other=spool-workstation
		[ "$prefix" = rulo ] || other=rulo-workstation
		docker image inspect "$image" >/dev/null 2>&1 ||
			! docker image inspect "$other" >/dev/null 2>&1 || image=$other
	fi
	docker image inspect "$image" >/dev/null 2>&1 ||
		die "image $image is not built here (make image), and this script never pulls one"
	taken=
	while IFS=$'\t' read -r vol _ _; do
		# a name goes into a docker mount spec, so it must be a volume name and
		# nothing more; a backup names its volumes under either prefix
		# for good (ADR-0074)
		case $vol in
		rulo-ws-*[!A-Za-z0-9_.-]* | rulo-ws- | spool-ws-*[!A-Za-z0-9_.-]* | spool-ws-) die "the manifest names $vol, not a workstation volume" ;;
		rulo-ws-* | spool-ws-*) ;;
		*) die "the manifest names $vol, not a workstation volume" ;;
		esac
		docker volume inspect "$vol" >/dev/null 2>&1 && taken="$taken $vol"
	done <"$manifest"
	[ -z "$taken" ] || die "these volumes already exist:$taken — to restore over them, docker rm -f each, then docker volume rm each"
fi

mkdir -p "$data_dir"
chmod 700 "$data_dir"
tar -C "$stage/data" -cf - . | tar -C "$data_dir" -xpf -
if [ -n "$keys" ]; then
	for f in "$stage"/keys/*; do
		cp "$f" "$data_dir/"
		chmod 600 "$data_dir/${f##*/}"
		# Run as root, the copy would be root's and the hub, which runs as
		# the data directory's owner, could not read it (#783).
		[ "$(id -u)" != 0 ] || chown --reference="$data_dir" "$data_dir/${f##*/}"
	done
fi
printf 'data directory %s\n' "$data_dir"

if [ "$volumes" = 1 ]; then
	mounts=()
	while IFS=$'\t' read -r vol id name; do
		[ -n "$vol" ] || continue
		# both label sets, as the hub labels what it creates, so a hub of
		# either name finds the loop's volume (ADR-0074)
		labels=(--label "rulo.loop.id=$id" --label "rulo.loop.name=$name")
		# until 1.1 (ADR-0074)
		labels+=(--label "spool.loop.id=$id" --label "spool.loop.name=$name")
		docker volume create "${labels[@]}" "$vol" >/dev/null
		if [ -z "$volumes_file" ]; then
			docker run --rm -i --network none --user 0 --entrypoint tar \
				-v "$vol:/v" "$image" -C /v --numeric-owner -xpf - <"$stage/volumes/$vol.tar"
		else
			mounts+=(-v "$vol:/r/volumes/$vol")
		fi
		printf 'volume %s (loop %s)\n' "$vol" "${name:-id $id}"
	done <"$manifest"
	if [ ${#mounts[@]} -gt 0 ]; then
		unpack "$volumes_file" | docker run --rm -i --network none --user 0 --entrypoint tar \
			"${mounts[@]}" "$image" -C /r --numeric-owner -xpf - volumes
	fi
fi
if [ "$volumes" = 1 ] && [ ! -s "$manifest" ] && [ -z "$volumes_file" ]; then
	printf '%s: no volumes restored; if the backup wrote a *-volumes-<ts>.tar.gz beside it, --volumes restores it\n' "$me" >&2
fi

[ -f "$data_dir/hub.key" ] ||
	printf '%s: no hub.key restored; a sealed database will not start without it (see --forget-secrets, ADR-0046)\n' "$me" >&2
if [ -d "$data_dir/worktrees" ] && [ -n "$(ls -A "$data_dir/worktrees")" ]; then
	printf '%s: worktrees/ was restored, but each worktree points at its source repo; run `git worktree repair` there if it moved\n' "$me" >&2
fi
