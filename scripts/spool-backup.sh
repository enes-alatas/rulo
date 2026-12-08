#!/usr/bin/env bash
# Backs up a stopped hub: its data directory and every docker workstation
# volume, as three files (#708, #948). Installed as
# /usr/local/sbin/rulo-backup.sh; it keeps its name in the repository until
# 1.1, because every published release's docs fetch it from main by that
# name (ADR-0074).
#
#   rulo-backup.sh [--data-dir DIR] [--out DIR] [--keep N]
#                  [--image IMAGE] [--no-volumes]
#
# rulo-data-<ts>.tar.gz     the data directory without its two credentials.
# rulo-volumes-<ts>.tar.gz  every rulo-ws-* and spool-ws-* volume, and a
#                           manifest naming each volume's loop (none with
#                           --no-volumes).
# rulo-keys-<ts>.tar        hub.key and operator-token.
# --keep N                  once this backup is written, delete all but the
#                           newest N in --out, the new one among them (#1600).
# Run as spool-backup.sh, it names the files spool-*, as before the rename.
#
# Keep the keys file apart from the data file (README, ADR-0046): a copy of
# the database holds its secrets sealed under hub.key, so the pair together
# is as sensitive as the secrets themselves. The volumes file is sensitive
# on its own too: a workstation volume holds what its loop holds (its hub
# MCP token, its own GitHub token, its memory). All three are written 0600.
#
# The hub must be stopped. Its database (rulo.db, or spool.db on a hub made
# before the rename) runs in WAL mode with synchronous(NORMAL), so a copy of
# a running hub's file can miss commits, and a volume copied while its loop
# is awake is copied half-written. The script refuses when a process holds
# the database open. Running workstation containers are stopped for the
# copy and started again afterwards; their volumes are read through the
# local workstation image (never pulled), as root, with ownership kept
# numeric.
set -euo pipefail

# The files are named after the name this script was run as, as the binary
# answers to its own (ADR-0074): a v0.9 upgrade installs it as
# spool-backup.sh, runs it, and takes only spool-data-* and spool-keys-*
# from what it prints. An operator's timer that calls the old path gets the
# old names too, and --keep below counts both as one history.
# until 1.1 (ADR-0074)
case ${0##*/} in
spool-*) prefix=spool ;;
*) prefix=rulo ;;
esac
me=$prefix-backup

# The data directory: RULO_DATA_DIR, then SPOOL_DATA_DIR, then ~/.rulo, or
# ~/.spool when only that one exists, as the hub picks it (ADR-0074). A
# system unit sets no HOME (#1601), so the default needs one.
# until 1.1 (ADR-0074)
data_dir=${RULO_DATA_DIR:-${SPOOL_DATA_DIR:-}}
if [ -z "$data_dir" ] && [ -n "${HOME:-}" ]; then
	data_dir=$HOME/.rulo
	[ -d "$data_dir" ] || [ ! -d "$HOME/.spool" ] || data_dir=$HOME/.spool
fi
out=.
image=
volumes=1
keep=

usage() { sed -n '8,18p' "$0" | sed 's/^# \{0,1\}//' >&2; exit 2; }
die() { printf '%s: %s\n' "$me" "$1" >&2; exit 1; }

# volume_label VOLUME KEY is the label's value, or nothing when the volume
# has no such label.
volume_label() {
	local v
	v=$(docker volume inspect -f "{{index .Labels \"$2\"}}" "$1")
	[ "$v" != "<no value>" ] || v=
	printf '%s' "$v"
}

while [ $# -gt 0 ]; do
	case $1 in
	--data-dir) data_dir=${2:?}; shift 2 ;;
	--out) out=${2:?}; shift 2 ;;
	--image) image=${2:?}; shift 2 ;;
	--no-volumes) volumes=0; shift ;;
	--keep) keep=${2:?}; shift 2 ;;
	-h | --help) usage ;;
	*) printf '%s: unknown argument %s\n' "$me" "$1" >&2; usage ;;
	esac
done

case $keep in
"") ;;
0* | *[!0-9]*) die "--keep takes a count of backups, 1 or more (got $keep)" ;;
esac
[ -n "$data_dir" ] || die "no --data-dir, and no HOME to default it from"
# The database the hub opens: rulo.db, or spool.db when only that one is
# there (internal/datadir, ADR-0074). With both there the hub refuses to
# start, since which one is the fleet is a guess, and so does this (#1885).
db=rulo.db
# until 1.1 (ADR-0074)
[ -e "$data_dir/$db" ] || [ ! -f "$data_dir/spool.db" ] || db=spool.db
if [ -e "$data_dir/rulo.db" ] && [ -f "$data_dir/spool.db" ]; then
	die "$data_dir holds two hub databases, rulo.db and spool.db, and which one is the fleet is a guess: move the one that isn't aside, with its -wal and -shm files, then try again"
fi
[ -f "$data_dir/$db" ] || die "no rulo.db or spool.db in $data_dir — is --data-dir right?"
[ -d "$out" ] || die "--out $out is not a directory"
data_dir=$(cd "$data_dir" && pwd)
out=$(cd "$out" && pwd)
case $out/ in "$data_dir"/*) die "--out must not be inside the data directory" ;; esac

# The pids holding a file open: lsof where there is one, /proc otherwise.
# Either sees only the caller's processes unless it is root, so run this as
# the hub's user or as root: as anyone else, the check passes against a
# running hub.
holders() {
	if command -v lsof >/dev/null 2>&1; then
		lsof -t -- "$1" 2>/dev/null || true
	elif [ -d /proc/self/fd ]; then
		local fd
		for fd in /proc/[0-9]*/fd/*; do
			if [ "$(readlink "$fd" 2>/dev/null)" = "$1" ]; then
				fd=${fd#/proc/}
				echo "${fd%%/*}"
			fi
		done | sort -u
	fi
}
# A copy of the open database can be torn. The unit's name doesn't follow
# this script's: a hub upgraded from v0.9 keeps spool.service.
pids=$(holders "$data_dir/$db")
[ -z "$pids" ] || die "$db is open in process $(echo $pids) — stop the hub first (systemctl stop rulo, or spool on a hub installed before the rename)"

umask 077
ts=$(date -u +%Y%m%dT%H%M%SZ)
# the shape of ts, for --keep to know this script's files by
stamp='[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]T[0-9][0-9][0-9][0-9][0-9][0-9]Z'
stage=$(mktemp -d "$out/.$me.XXXXXX")
restart=()
cleanup() {
	local c
	for c in "${restart[@]+"${restart[@]}"}"; do
		docker start "$c" >/dev/null || printf '%s: could not restart %s\n' "$me" "$c" >&2
	done
	rm -rf "$stage"
	# a backup cut short leaves no half-written file (#1089)
	rm -f "$out/$prefix"-*-"$ts".*.part
}
trap cleanup EXIT

echo 1 >"$stage/FORMAT"
mkdir "$stage/volumes"
: >"$stage/manifest.tsv"

# pigz writes the same gzip on every core (#948); gzip is the fallback, on
# one.
compress=(gzip)
if command -v pigz >/dev/null 2>&1; then
	compress=(pigz)
else
	printf '%s: compressing on one core; install pigz to use them all\n' "$me" >&2
fi

volumes_out=
if [ "$volumes" = 1 ]; then
	docker info >/dev/null 2>&1 ||
		die "docker is not reachable; back up the volumes with it running, or pass --no-volumes for a bare-only hub"
	# The local workstation image reads the volumes: the one built under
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
	# The volumes go in a file of their own, written in one pass: one
	# container mounts every volume read-only and tars them all, straight
	# into the compressor, so no volume is staged on disk first (#948). It
	# mounts the volumes and their manifest, never the data directory, so
	# the image never sees hub.key.
	mkdir "$stage/vmeta"
	echo volumes-1 >"$stage/vmeta/FORMAT"
	: >"$stage/vmeta/manifest.tsv"
	mounts=()
	# Every rulo-ws-* and spool-ws-* volume, labelled or not
	# (ADR-0074): a hub names a loop's volume <name>-ws-<loop id> and labels
	# it at creation, and a loop's spool-ws-* volume stays beside its
	# rulo-ws-* copy until the next upgrade. A volume made by hand, as when
	# loops move from another machine, has no labels, and the hub runs on
	# it all the same (#844). Its id is then read off its name.
	# for good (ADR-0074)
	for vol in $(docker volume ls -q --filter name=rulo-ws-) $(docker volume ls -q --filter name=spool-ws-); do
		case $vol in rulo-ws-?* | spool-ws-?*) ;; *) continue ;; esac
		id=$(volume_label "$vol" rulo.loop.id)
		[ -n "$id" ] || id=$(volume_label "$vol" spool.loop.id)
		name=$(volume_label "$vol" rulo.loop.name)
		[ -n "$name" ] || name=$(volume_label "$vol" spool.loop.name)
		labelled=$id
		[ -n "$id" ] || id=${vol#*-ws-}
		# Every running container that mounts it, whatever its name: a
		# rulo-ws-* workstation runs on its loop's spool-ws-* volume until
		# the copy (ADR-0074).
		for c in $(docker ps -q --filter "volume=$vol"); do
			docker stop "$c" >/dev/null
			restart+=("$c")
		done
		mounts+=(-v "$vol:/b/volumes/$vol:ro")
		printf '%s\t%s\t%s\n' "$vol" "$id" "$name" >>"$stage/vmeta/manifest.tsv"
		if [ -z "$labelled" ]; then
			printf 'volume %s (loop id %s, no loop labels: a restore adds them)\n' "$vol" "$id"
		else
			printf 'volume %s (loop %s)\n' "$vol" "${name:-id $id}"
		fi
	done
	if [ ${#mounts[@]} -gt 0 ]; then
		volumes_out=$out/$prefix-volumes-$ts.tar.gz
		# --log-driver none: docker would also write the whole stream into
		# the container's log, needing its size again on docker's disk
		# (#1089).
		docker run --rm --log-driver none --network none --user 0 --entrypoint tar \
			-v "$stage/vmeta:/b/meta:ro" "${mounts[@]}" "$image" \
			--numeric-owner -C /b/meta -cf - FORMAT manifest.tsv -C /b volumes |
			"${compress[@]}" >"$volumes_out.part"
		mv "$volumes_out.part" "$volumes_out"
	fi
fi

data_out=$out/$prefix-data-$ts.tar.gz
keys_out=$out/$prefix-keys-$ts.tar
# One pass writes the data file: its format marker and an empty manifest,
# which a restore from before #948 reads as "no volumes here", then the
# data directory read in place under data/, less what goes in the keys file
# (hub.key, any hub.key.* a cut-short start left behind, and
# operator-token). A cloud sign-in the hub was stopped in holds the
# account's tokens unsealed; the hub removes it as it starts, and it is
# never copied.
# GNU tar renames with --transform, the BSD tar macOS ships with -s, which
# takes the same expression (#1311).
rename=(--transform "s,^\.,data,S")
if tar --version 2>/dev/null | grep -q bsdtar; then
	rename=(-s ",^\.,data,S")
fi
# Every option goes before the first name: BSD tar reads a word after a
# name as another name, all but -C, and GNU tar takes them there too.
# Nothing staged starts with . or is named like a key, so the excludes and
# the rename touch only the data directory's members.
tar -cf - --exclude ./hub.key --exclude "./hub.key.*" \
	--exclude ./operator-token --exclude ./cloud-sign-in "${rename[@]}" \
	-C "$stage" FORMAT manifest.tsv volumes -C "$data_dir" . | "${compress[@]}" >"$data_out.part"
mv "$data_out.part" "$data_out"

keys=()
for f in hub.key operator-token; do
	[ -f "$data_dir/$f" ] && keys+=("$f")
done
if [ ${#keys[@]} -gt 0 ]; then
	tar -C "$data_dir" -cf "$keys_out.part" "${keys[@]}"
	mv "$keys_out.part" "$keys_out"
fi
[ -f "$data_dir/hub.key" ] ||
	printf '%s: warning: %s has no hub.key; a sealed %s cannot be opened without the one it was sealed under\n' "$me" "$data_dir" "$db" >&2


# --keep N: once this backup is written, delete every older backup in --out
# beyond the newest N, by its timestamp (#1600). A backup is the data, keys
# and volumes files that share one, any of them missing, as a --no-volumes
# run's or an upgrade's are, under either name, so a backup directory from
# before the rename keeps one history (ADR-0074). Only names this
# script writes are read, so no other file in --out is touched, and the one
# just written always stays. What is deleted goes to stderr: the upgrade
# reads this script's stdout for the files it wrote.
if [ -n "$keep" ]; then
	stamps=
	# for good (ADR-0074)
	for f in "$out"/rulo-*-* "$out"/spool-*-*; do
		[ -f "$f" ] || continue
		case ${f##*/} in
		rulo-data-$stamp.tar.gz | rulo-volumes-$stamp.tar.gz | rulo-keys-$stamp.tar) ;;
		spool-data-$stamp.tar.gz | spool-volumes-$stamp.tar.gz | spool-keys-$stamp.tar) ;;
		*) continue ;;
		esac
		stamp_of=${f##*/}
		stamp_of=${stamp_of#*-*-}
		stamps="$stamps${stamp_of%%.*}
"
	done
	printf '%s' "$stamps" | sort -ru | sed "1,${keep}d" | while read -r old; do
		[ "$old" != "$ts" ] || continue
		# for good (ADR-0074)
		for p in rulo spool; do
			rm -f "$out/$p-data-$old.tar.gz" "$out/$p-volumes-$old.tar.gz" "$out/$p-keys-$old.tar"
		done
		printf '%s: deleted the backup of %s (--keep %s)\n' "$me" "$old" "$keep" >&2
	done
fi

printf '%s\n' "$data_out"
[ -z "$volumes_out" ] || printf '%s\n' "$volumes_out"
[ ${#keys[@]} -eq 0 ] || printf '%s   <- store apart from the data file\n' "$keys_out"
