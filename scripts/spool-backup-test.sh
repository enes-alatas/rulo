#!/usr/bin/env bash
# Exercises scripts/spool-backup.sh and scripts/spool-restore.sh (#708)
# against a stub docker: a backup and a restore round-trip a data
# directory and its workstation volumes, keep the credentials in their own
# file, and every refusal leaves the host as it was.
#
# Most of it runs them as scripts/spool-*.sh, as a v0.9 upgrade installs
# them and an operator's timer calls them, on a hub of that age:
# spool.db, spool-ws-* volumes, spool-* files. The part after it runs
# them as rulo-backup.sh and rulo-restore.sh, on a hub made since the
# rename and on a mix of both (ADR-0074, #1792).
#
# The stub keeps each volume as a directory and runs the image's tar as the
# host's, so what the test proves is the scripts' bookkeeping (which
# volumes, which labels, stop and restart, read-only on the way out), not
# docker. The PR that added this records a round-trip against a real hub.
set -uo pipefail

cd "$(dirname "$0")/.."
root=$(pwd)
failures=0
work=$(mktemp -d)
tab=$'\t'
trap 'rm -rf "$work"' EXIT

fail() { printf 'FAIL %s\n' "$1"; failures=$((failures + 1)); }
pass() { printf 'ok   %s\n' "$1"; }
check() { if eval "$2"; then pass "$1"; else fail "$1"; fi; }

# The scripts keep their names in the repository until 1.1, because every
# published release's docs fetch them from main by those names (ADR-0074).
# Installed, they are rulo-backup.sh and rulo-restore.sh; what each is
# called is all that tells the two apart, so a link here stands in.
sb=scripts/spool-backup.sh
sr=scripts/spool-restore.sh
mkdir "$work/names"
ln -s "$root/scripts/spool-backup.sh" "$work/names/rulo-backup.sh"
ln -s "$root/scripts/spool-restore.sh" "$work/names/rulo-restore.sh"
rb=$work/names/rulo-backup.sh
rr=$work/names/rulo-restore.sh

export STUB=$work/docker
mkdir -p "$work/bin" "$STUB/volumes" "$STUB/containers"
cat >"$work/bin/docker" <<'STUB'
#!/usr/bin/env bash
echo "$*" >>"$STUB/log"
label() { sed -n "s/.*Labels \"\([^\"]*\)\".*/\1/p" <<<"$1"; }
case $1 in
info) [ -z "${STUB_DOWN:-}" ] ;;
image) case " ${STUB_IMAGES:-spool-workstation} " in *" $3 "*) ;; *) exit 1 ;; esac ;;
volume)
	case $2 in
	ls)
		# -q, then --filter label=KEY or name=PART, as docker filters.
		for v in $(ls "$STUB/volumes"); do
			case ${5-} in
			label=*) [ -f "$STUB/volumes/$v/${5#label=}" ] || continue ;;
			name=*) [[ $v == *"${5#name=}"* ]] || continue ;;
			esac
			echo "$v"
		done ;;
	inspect)
		if [ "$3" = -f ]; then cat "$STUB/volumes/$5/$(label "$4")" 2>/dev/null || echo "<no value>"; else [ -d "$STUB/volumes/$3" ]; fi ;;
	create)
		shift 2; labels=()
		while [ "$1" = --label ]; do labels+=("$2"); shift 2; done
		mkdir -p "$STUB/volumes/$1/data"
		for l in "${labels[@]}"; do printf '%s' "${l#*=}" >"$STUB/volumes/$1/${l%%=*}"; done
		echo "$1" ;;
	esac ;;
ps)
	# -q --filter volume=V: the running containers that mount V. A
	# container mounts the volume of its own name, or the one its .vol
	# file names.
	want=${4#volume=}
	for c in $(ls "$STUB/containers" | grep -v '\.vol$'); do
		[ "$(cat "$STUB/containers/$c")" = true ] || continue
		v=$c
		[ ! -f "$STUB/containers/$c.vol" ] || v=$(cat "$STUB/containers/$c.vol")
		[ "$v" != "$want" ] || echo "$c"
	done ;;
stop) echo false >"$STUB/containers/$2"; echo "$2" ;;
start) echo true >"$STUB/containers/$2"; echo "$2" ;;
run)
	shift; mounts=()
	# a container that dies partway, as one whose disk fills
	[ -z "${STUB_RUN_FAIL:-}" ] || { echo partial; exit 1; }
	while [ $# -gt 0 ]; do
		case $1 in
		--rm | -i) shift ;;
		--network | --user | --entrypoint | --log-driver) shift 2 ;;
		-v) mounts+=("$2"); shift 2 ;;
		spool-workstation | rulo-workstation) echo "$1" >"$STUB/image"; shift; break ;;
		*) echo "stub docker: unexpected $1" >&2; exit 1 ;;
		esac
	done
	# The container's filesystem is a scratch tree with each mount copied
	# in at its target, and copied back out afterwards unless it is :ro.
	root=$(mktemp -d)
	host() { case $1 in /*) echo "$1" ;; *) echo "$STUB/volumes/$1/data" ;; esac; }
	for m in "${mounts[@]}"; do
		IFS=: read -r src dst _ <<<"$m"
		mkdir -p "$root$dst" && cp -a "$(host "$src")/." "$root$dst/"
	done
	args=() prev=
	for a in "$@"; do
		if [ "$prev" = -C ]; then args+=("$root$a"); else args+=("$a"); fi
		prev=$a
	done
	tar "${args[@]}"
	rc=$?
	for m in "${mounts[@]}"; do
		IFS=: read -r src dst mode <<<"$m"
		[ "$mode" = ro ] && continue
		rm -rf "$(host "$src")" && mkdir -p "$(host "$src")" && cp -a "$root$dst/." "$(host "$src")/"
	done
	rm -rf "$root"
	exit "$rc" ;;
*) echo "stub docker: unexpected $1" >&2; exit 1 ;;
esac
STUB
chmod +x "$work/bin/docker"
export PATH=$work/bin:$PATH

# A hub's data directory, a stray hub.key.* from a cut-short start, a cloud
# sign-in a stopped hub left holding its tokens, and three
# volumes: one whose container is running, one whose container is gone, and
# one made by hand with no labels at all (#844).
src=$work/src
mkdir -p "$src/files" "$src/homes/bare1"
printf 'db' >"$src/spool.db"
printf 'synthetic-hub-key\n' >"$src/hub.key"
printf 'synthetic-hub-key-tmp\n' >"$src/hub.key.123"
printf 'synthetic-operator-token\n' >"$src/operator-token"
mkdir -p "$src/cloud-sign-in/login-1"
printf 'synthetic-refresh' >"$src/cloud-sign-in/login-1/.credentials.json"
printf 'attachment' >"$src/files/0011223344556677-a.txt"
# A dotfile at the top and a relative symlink: the archive renames members
# under data/, and must leave a link's target as it was (#948).
printf 'dot' >"$src/.dotfile"
ln -s ./files/0011223344556677-a.txt "$src/link"
for v in a b; do
	mkdir -p "$STUB/volumes/spool-ws-$v/data/.claude"
	printf "loop-$v" >"$STUB/volumes/spool-ws-$v/spool.loop.id"
	printf "name-$v" >"$STUB/volumes/spool-ws-$v/spool.loop.name"
	printf "memory-$v" >"$STUB/volumes/spool-ws-$v/data/.claude/notes.md"
done
mkdir -p "$STUB/volumes/spool-ws-c/data/.claude"
printf "memory-c" >"$STUB/volumes/spool-ws-c/data/.claude/notes.md"
echo true >"$STUB/containers/spool-ws-a"

out=$work/out
mkdir "$out"

# A process holding spool.db open is a running hub.
sleep 30 3<"$src/spool.db" &
holder=$!
bash "$sb" --data-dir "$src" --out "$out" >/dev/null 2>"$work/err"
check "backup refuses while spool.db is open" '[ $? -ne 0 ] && grep -q "stop the hub" "$work/err" && [ -z "$(ls "$out")" ]'
kill "$holder" 2>/dev/null
wait "$holder" 2>/dev/null

STUB_DOWN=1 bash "$sb" --data-dir "$src" --out "$out" >/dev/null 2>"$work/err"
check "backup refuses without docker unless --no-volumes" '[ $? -ne 0 ] && grep -q -- "--no-volumes" "$work/err"'

bash "$sb" --data-dir "$src" --out "$src/files" >/dev/null 2>&1
check "backup refuses an --out inside the data directory" '[ $? -ne 0 ]'

env -u HOME bash "$sb" --out "$out" >/dev/null 2>"$work/err"
check "with no --data-dir and no HOME, backup refuses and says so" '[ $? -ne 0 ] && grep -q "no HOME" "$work/err" && [ -z "$(ls -A "$out")" ]'
env -u HOME bash "$sr" --data "$src/spool.db" >/dev/null 2>"$work/err"
check "with no --data-dir and no HOME, restore refuses and says so" '[ $? -ne 0 ] && grep -q "no HOME" "$work/err"'

STUB_RUN_FAIL=1 bash "$sb" --data-dir "$src" --out "$out" >/dev/null 2>"$work/err"
check "a backup cut short leaves no half-written file in --out (#1089)" '[ $? -ne 0 ] && [ -z "$(ls -A "$out")" ] && grep -qx "start spool-ws-a" "$STUB/log"'

: >"$STUB/log"
env -u HOME bash "$sb" --data-dir "$src" --out "$out" >"$work/stdout" 2>"$work/err"
check "backup succeeds on a stopped hub, with no HOME as under a system unit (#1601)" '[ $? -eq 0 ]'
data=$(ls "$out"/spool-data-*.tar.gz)
vols=$(ls "$out"/spool-volumes-*.tar.gz)
keys=$(ls "$out"/spool-keys-*.tar)
check "all three files are 0600" '[ "$(stat -c %a "$data" "$vols" "$keys" | sort -u)" = 600 ]'
check "the data file holds no credential" '! tar -tzf "$data" | grep -qE "hub\.key|operator-token|cloud-sign-in"'
check "the keys file holds only the two credentials" '[ "$(tar -tf "$keys" | sort | tr "\n" " ")" = "hub.key operator-token " ]'
check "one container reads every volume, read-only" '[ "$(grep -c "^run" "$STUB/log")" = 1 ] && [ "$(grep "^run" "$STUB/log" | grep -o -- "-v [^ ]*:/b/volumes/[^ ]*:ro" | wc -l)" = 3 ] && ! grep "^run" "$STUB/log" | grep -o -- "-v [^ ]*" | grep -qv ":ro$"'
check "that container never mounts the data directory" '! grep "^run" "$STUB/log" | grep -qF -- "$src"'
check "that container keeps no log of the stream it writes (#1089)" 'grep "^run" "$STUB/log" | grep -q -- "--log-driver none"'
check "a running workstation is stopped and started again" 'grep -qx "stop spool-ws-a" "$STUB/log" && grep -qx "start spool-ws-a" "$STUB/log" && ! grep -q "stop spool-ws-b" "$STUB/log"'
check "no staging directory is left behind" '[ "$(ls -A "$out" | wc -l)" = 3 ]'
check "a volume with no labels is backed up, its id read off its name" 'grep -qx "volume spool-ws-c (loop id c, no loop labels: a restore adds them)" "$work/stdout" && tar -xzOf "$vols" manifest.tsv | grep -qx "spool-ws-c${tab}c${tab}"'
check "the archive keeps the layout every restore reads" '[ "$(tar -tzf "$data" | grep -vE "^(data|volumes)/." | sort | tr "\n" " ")" = "FORMAT data/ manifest.tsv volumes/ " ] && tar -tzf "$data" | grep -qx "data/spool.db" && [ -z "$(tar -tzf "$data" | grep "^volumes/.")" ]'
check "the volumes file holds each volume as a directory" '[ "$(tar -xzOf "$vols" FORMAT)" = volumes-1 ] && tar -tzf "$vols" | grep -qx "volumes/spool-ws-a/.claude/notes.md"'

# Restore onto a fresh host: the volumes are gone.
mv "$STUB/volumes" "$work/old-volumes"
mkdir "$STUB/volumes"
dst=$work/dst
env -u HOME bash "$sr" --data "$data" --volumes "$vols" --keys "$keys" --data-dir "$dst" >/dev/null 2>"$work/err"
check "restore succeeds onto a fresh host, with no HOME (#1601)" '[ $? -eq 0 ]'
check "the data directory round-trips" 'diff -r "$src" "$dst" >"$work/diff"; [ "$(sort "$work/diff" | tr "\n" " ")" = "Only in $src: cloud-sign-in Only in $src: hub.key.123 " ]'
check "a symlink keeps its target" '[ "$(readlink "$dst/link")" = ./files/0011223344556677-a.txt ]'
check "the restored directory is 0700 and its keys 0600" '[ "$(stat -c %a "$dst")" = 700 ] && [ "$(stat -c %a "$dst/hub.key" "$dst/operator-token" | sort -u)" = 600 ]'
check "the volumes round-trip with their labels, and gain the new label set (ADR-0074)" '(for v in a b; do diff -r "$work/old-volumes/spool-ws-$v" "$STUB/volumes/spool-ws-$v" -x rulo.loop.id -x rulo.loop.name && [ "$(cat "$STUB/volumes/spool-ws-$v/rulo.loop.id")" = "loop-$v" ] && [ "$(cat "$STUB/volumes/spool-ws-$v/rulo.loop.name")" = "name-$v" ] || exit 1; done)'
check "a volume backed up with no labels is restored with them" 'diff -r "$work/old-volumes/spool-ws-c/data" "$STUB/volumes/spool-ws-c/data" && [ "$(cat "$STUB/volumes/spool-ws-c/spool.loop.id")" = c ]'

mkdir "$work/out2"
bash "$sb" --data-dir "$dst" --out "$work/out2" >"$work/stdout2" 2>&1
check "a backup after the restore finds the volume labelled" '[ $? -eq 0 ] && grep -qx "volume spool-ws-c (loop id c)" "$work/stdout2" && ! grep -q "no loop labels" "$work/stdout2"'

bash "$sr" --data "$data" --volumes "$vols" --keys "$keys" --data-dir "$work/dst2" >/dev/null 2>"$work/err"
check "restore refuses volumes that exist, before writing anything" '[ $? -ne 0 ] && grep -q "spool-ws-a spool-ws-b" "$work/err" && [ ! -e "$work/dst2" ]'

bash "$sr" --data "$data" --data-dir "$work/novols" >/dev/null 2>"$work/err"
check "restore of the data file alone says where the volumes are" '[ $? -eq 0 ] && grep -q -- "--volumes" "$work/err" && [ -f "$work/novols/spool.db" ]'

# A volumes file whose manifest names something other than a volume: the
# name would go into a docker mount spec.
mkdir -p "$work/evil"
printf 'volumes-1\n' >"$work/evil/FORMAT"
printf 'spool-ws-x:/etc\tx\tx\n' >"$work/evil/manifest.tsv"
tar -C "$work/evil" -czf "$work/evil.tar.gz" FORMAT manifest.tsv
bash "$sr" --data "$data" --volumes "$work/evil.tar.gz" --data-dir "$work/dst-evil" >/dev/null 2>"$work/err"
check "restore refuses a manifest naming anything but a volume, before writing anything" '[ $? -ne 0 ] && grep -q "not a workstation volume" "$work/err" && [ ! -e "$work/dst-evil" ]'

# A backup from before #948 holds its volumes in the data file, one tar
# each; the restore still reads it.
old=$work/old-format
mkdir -p "$old/volumes" "$old/data"
echo 1 >"$old/FORMAT"
printf 'spool-ws-a\tloop-a\tname-a\n' >"$old/manifest.tsv"
tar -C "$work/old-volumes/spool-ws-a/data" -cf "$old/volumes/spool-ws-a.tar" .
cp -a "$src/spool.db" "$src/files" "$old/data/"
tar -C "$old" -czf "$work/old-data.tar.gz" FORMAT manifest.tsv volumes data
rm -rf "$STUB/volumes/spool-ws-a"
bash "$sr" --data "$work/old-data.tar.gz" --data-dir "$work/dst-old" >/dev/null 2>"$work/err"
check "a backup from before #948 still restores, volumes and all" '[ $? -eq 0 ] && diff -r "$work/old-volumes/spool-ws-a/data" "$STUB/volumes/spool-ws-a/data" && [ -f "$work/dst-old/spool.db" ]'

bash "$sr" --data "$data" --keys "$keys" --data-dir "$dst" --no-volumes >/dev/null 2>"$work/err"
check "restore refuses a data directory that is not empty" '[ $? -ne 0 ] && grep -q "not empty" "$work/err"'

bash "$sr" --data "$data" --data-dir "$work/nokeys" --no-volumes >/dev/null 2>"$work/err"
check "restore without keys warns that a sealed hub will not start" '[ $? -eq 0 ] && grep -q -- "--forget-secrets" "$work/err" && [ ! -e "$work/nokeys/hub.key" ]'

tar -C "$work" -cf "$work/bad-keys.tar" out
bash "$sr" --data "$data" --keys "$work/bad-keys.tar" --data-dir "$work/badkeys" --no-volumes >/dev/null 2>"$work/err"
check "restore refuses a keys file holding anything else" '[ $? -ne 0 ] && [ ! -e "$work/badkeys" ]'

bash "$sr" --data "$keys" --data-dir "$work/notdata" --no-volumes >/dev/null 2>&1
check "restore refuses a file that is not a backup" '[ $? -ne 0 ] && [ ! -e "$work/notdata" ]'

TMPDIR=$work/no-tmp bash "$sr" --data "$data" --data-dir "$work/notmp" --no-volumes >/dev/null 2>&1
check "restore stages beside the target, not in TMPDIR" '[ $? -eq 0 ] && [ -f "$work/notmp/spool.db" ]'
check "restore leaves no staging directory behind" '! ls -A "$work" | grep -q "^\.spool-restore\."'

# pigz, where it is installed, compresses on every core and unpacks, and
# what it writes is the same gzip any restore reads (#948). The stub logs
# and hands over to gzip.
mkdir -p "$work/pigz-bin" "$work/out3"
cat >"$work/pigz-bin/pigz" <<'PIGZ'
#!/usr/bin/env bash
echo "pigz $*" >>"$STUB/pigz-log"
exec gzip "$@"
PIGZ
chmod +x "$work/pigz-bin/pigz"
PATH=$work/pigz-bin:$PATH bash "$sb" --data-dir "$dst" --out "$work/out3" --no-volumes >/dev/null 2>"$work/err"
rc=$?
data3=$(ls "$work/out3"/spool-data-*.tar.gz)
check "with pigz the backup compresses through it, and says nothing about one core" '[ "$rc" -eq 0 ] && grep -qx "pigz " "$STUB/pigz-log" && ! grep -q "one core" "$work/err"'
check "what pigz wrote is gzip that plain tar reads" 'gzip -t "$data3" && tar -tzf "$data3" | grep -qx "data/spool.db"'
PATH=$work/pigz-bin:$PATH bash "$sr" --data "$data3" --data-dir "$work/dst3" --no-volumes >/dev/null 2>&1
check "with pigz the restore unpacks through it" '[ $? -eq 0 ] && grep -q "^pigz -dc" "$STUB/pigz-log" && [ -f "$work/dst3/spool.db" ]'

# Without pigz: a PATH of everything the host has but pigz, so the check
# holds whether or not the host installed it.
mkdir -p "$work/nopigz-bin" "$work/out4"
IFS=: read -ra path_dirs <<<"$PATH"
for d in "${path_dirs[@]}"; do
	for f in "$d"/*; do
		n=${f##*/}
		[ "$n" = pigz ] || [ ! -x "$f" ] || [ -e "$work/nopigz-bin/$n" ] || ln -s "$f" "$work/nopigz-bin/$n"
	done
done
PATH=$work/nopigz-bin bash "$sb" --data-dir "$dst" --out "$work/out4" --no-volumes >/dev/null 2>"$work/err"
check "without pigz the backup says it compresses on one core" '[ $? -eq 0 ] && grep -q "one core" "$work/err"'


# macOS ships BSD tar, which has no --transform and renames with -s
# (#1311), nor --occurrence, which it spells -q (#1314). A stand-in that
# answers as bsdtar, refuses both, and runs GNU tar for -s and -q, shows
# the backup and the restore pick the BSD spelling. Like BSD tar, it
# reads every word after the first name as a name, but -C and its
# directory, so an option placed there fails as on a Mac (a Mac run on
# #1312 found that). It proves the choice and the order, not BSD tar
# itself, which a Mac run checks.
mkdir -p "$work/bsd-bin"
gnu_tar=$(command -v tar)
cat >"$work/bsd-bin/tar" <<BSD
#!/usr/bin/env bash
[ "\$1" = --version ] && { echo 'bsdtar 3.5.3 - libarchive 3.5.3'; exit 0; }
args=()
names=0
while [ \$# -gt 0 ]; do
	if [ \$names = 1 ]; then
		case \$1 in
		-C) args+=(-C "\$2"); shift 2; continue ;;
		-*) echo "tar: \$1: Cannot stat: No such file or directory" >&2; exit 1 ;;
		esac
		args+=("\$1"); shift; continue
	fi
	case \$1 in
	--transform*|--occurrence*) echo "tar: Option \${1%%=*} is not supported" >&2; exit 1 ;;
	-q) args+=(--occurrence=1); shift ;;
	-s) args+=(--transform "s\$2"); shift 2 ;;
	-C|-f|-cf|-xf|-tf|-czf|-xzf|-tzf|--exclude) args+=("\$1" "\$2"); shift 2 ;;
	-*) args+=("\$1"); shift ;;
	*) names=1; args+=("\$1"); shift ;;
	esac
done
exec "$gnu_tar" "\${args[@]}"
BSD
chmod +x "$work/bsd-bin/tar"
mkdir "$work/out-bsd"
PATH=$work/bsd-bin:$PATH bash "$sb" --data-dir "$dst" --out "$work/out-bsd" --no-volumes >/dev/null 2>"$work/err"
bsd_data=$(ls "$work/out-bsd"/spool-data-*.tar.gz 2>/dev/null)
check "with BSD tar the backup renames with -s, into the same layout" '[ -n "$bsd_data" ] && tar -tzf "$bsd_data" | grep -qx "data/spool.db" && ! tar -tzf "$bsd_data" | grep -qE "hub\.key|operator-token"'

# BSD tar has no --occurrence either; a restore reads a volumes file's
# FORMAT and manifest with -q there (#1314). Onto a fresh host again.
mv "$STUB/volumes" "$work/pre-bsd-volumes"
mkdir "$STUB/volumes"
PATH=$work/bsd-bin:$PATH bash "$sr" --data "$data" --volumes "$vols" --data-dir "$work/dst-bsd" >/dev/null 2>"$work/err"
check "with BSD tar a restore reads the volumes file and restores its volumes" '[ $? -eq 0 ] && [ -f "$work/dst-bsd/spool.db" ] && diff -r "$work/old-volumes/spool-ws-b/data" "$STUB/volumes/spool-ws-b/data" && [ "$(cat "$STUB/volumes/spool-ws-c/spool.loop.id")" = c ]'


# --keep N (#1600): after a backup succeeds, only the newest N backups stay
# in --out, each deleted whole, and nothing else there is touched.
keepdir=$work/out-keep
mkdir "$keepdir"
for n in 1 2 3 4 5; do
	: >"$keepdir/spool-data-2026010${n}T000000Z.tar.gz"
	: >"$keepdir/spool-keys-2026010${n}T000000Z.tar"
done
: >"$keepdir/spool-volumes-20260101T000000Z.tar.gz"
: >"$keepdir/spool-volumes-20260105T000000Z.tar.gz"
# a backup with no data file left, and files that only look like backups
: >"$keepdir/spool-volumes-20251231T000000Z.tar.gz"
for other in notes.txt spool-data-old.tar.gz spool-data-20260101T000000Z.tar.gz.bak spool-keys-2026T1.tar; do
	: >"$keepdir/$other"
done
snapshot() { ls -A "$keepdir" | sort | tr "\n" " "; }
before=$(snapshot)
for bad in 0 -1 abc 03 ""; do
	bash "$sb" --data-dir "$dst" --out "$keepdir" --no-volumes --keep "$bad" >/dev/null 2>"$work/err"
	check "--keep '$bad' refuses before writing anything" '[ $? -ne 0 ] && [ "$(snapshot)" = "$before" ]'
done
STUB_RUN_FAIL=1 bash "$sb" --data-dir "$dst" --out "$keepdir" --keep 3 >/dev/null 2>"$work/err"
check "a failed backup with --keep deletes nothing" '[ $? -ne 0 ] && [ "$(snapshot)" = "$before" ]'
bash "$sb" --data-dir "$dst" --out "$keepdir" --no-volumes --keep 3 >"$work/stdout" 2>"$work/err"
check "a backup with --keep 3 succeeds" '[ $? -eq 0 ]'
new=$(sed -n "s|^$keepdir/spool-data-\(.*\)\.tar\.gz$|\1|p" "$work/stdout")
check "--keep 3 leaves the new backup and the two newest before it, whole" \
	'[ -n "$new" ] && [ "$(ls "$keepdir" | sed -n "s/^spool-[a-z]*-\([0-9]\{8\}T[0-9]\{6\}Z\)\.tar\(\.gz\)\{0,1\}$/\1/p" | sort -u | tr "\n" " ")" = "20260104T000000Z 20260105T000000Z $new " ] && [ -f "$keepdir/spool-volumes-20260105T000000Z.tar.gz" ] && [ -f "$keepdir/spool-keys-20260104T000000Z.tar" ]'
check "--keep deletes a backup whose data file is gone too" '[ ! -e "$keepdir/spool-volumes-20251231T000000Z.tar.gz" ]'
check "--keep touches no file it did not write" 'for other in notes.txt spool-data-old.tar.gz spool-data-20260101T000000Z.tar.gz.bak spool-keys-2026T1.tar; do [ -e "$keepdir/$other" ] || exit 1; done'
check "what --keep deletes goes to stderr, never stdout" 'grep -q "deleted the backup of 20260101T000000Z" "$work/err" && ! grep -q 2026010 "$work/stdout"'
sleep 1 # a backup a second later, so its timestamp is its own
bash "$sb" --data-dir "$dst" --out "$keepdir" --no-volumes >/dev/null 2>&1
check "without --keep nothing is deleted" '[ $? -eq 0 ] && [ "$(ls "$keepdir" | grep -c "^spool-data-[0-9]\{8\}T[0-9]\{6\}Z\.tar\.gz$")" = 4 ]'

# a clock set back leaves a backup dated after the new one; the new one stays
futuredir=$work/out-future
mkdir "$futuredir"
: >"$futuredir/spool-data-20991231T000000Z.tar.gz"
bash "$sb" --data-dir "$dst" --out "$futuredir" --no-volumes --keep 1 >"$work/stdout" 2>"$work/err"
check "--keep never deletes the backup it just wrote" '[ $? -eq 0 ] && [ -f "$(sed -n 1p "$work/stdout")" ] && [ -f "$futuredir/spool-data-20991231T000000Z.tar.gz" ]'

# Under the new names (#1792). A hub made since the rename: rulo.db, a
# rulo-ws-d volume, and a loop still on its spool-ws-e volume whose
# workstation already runs as rulo-ws-e, as one does until its copy
# (ADR-0074). Only rulo-workstation is built.
mv "$STUB/volumes" "$work/pre-rulo-volumes"
mkdir "$STUB/volumes"
rm -f "$STUB/containers"/*
: >"$STUB/log"
new=$work/new-hub
mkdir -p "$new/files"
printf 'rulo-db' >"$new/rulo.db"
printf 'synthetic-hub-key\n' >"$new/hub.key"
printf 'attachment' >"$new/files/a.txt"
mkdir -p "$STUB/volumes/rulo-ws-d/data" "$STUB/volumes/spool-ws-e/data"
printf loop-d >"$STUB/volumes/rulo-ws-d/rulo.loop.id"
printf name-d >"$STUB/volumes/rulo-ws-d/rulo.loop.name"
printf memory-d >"$STUB/volumes/rulo-ws-d/data/notes.md"
printf loop-e >"$STUB/volumes/spool-ws-e/spool.loop.id"
printf name-e >"$STUB/volumes/spool-ws-e/spool.loop.name"
printf memory-e >"$STUB/volumes/spool-ws-e/data/notes.md"
echo true >"$STUB/containers/rulo-ws-e"
echo spool-ws-e >"$STUB/containers/rulo-ws-e.vol"
export STUB_IMAGES=rulo-workstation

sleep 30 3<"$new/rulo.db" &
holder=$!
mkdir "$work/out-held"
bash "$rb" --data-dir "$new" --out "$work/out-held" >/dev/null 2>"$work/err"
check "rulo-backup.sh refuses while rulo.db is open" '[ $? -ne 0 ] && grep -q "rulo.db is open" "$work/err" && grep -q "systemctl stop rulo, or spool" "$work/err" && [ -z "$(ls -A "$work/out-held")" ]'
kill "$holder" 2>/dev/null
wait "$holder" 2>/dev/null

# A directory holding both databases: a hub running on the one the
# backup wouldn't copy still holds the directory, so it is refused too.
both=$work/both-dbs
mkdir -p "$both"
printf 'new' >"$both/rulo.db"
printf 'old' >"$both/spool.db"
sleep 30 3<"$both/spool.db" &
holder=$!
bash "$rb" --data-dir "$both" --out "$work/out-held" --no-volumes >/dev/null 2>"$work/err"
check "rulo-backup.sh refuses while spool.db beside rulo.db is open" '[ $? -ne 0 ] && grep -q "spool.db is open" "$work/err" && grep -q "or spool on a hub installed before the rename" "$work/err" && [ -z "$(ls -A "$work/out-held")" ]'
kill "$holder" 2>/dev/null
wait "$holder" 2>/dev/null

rout=$work/out-rulo
mkdir "$rout"
bash "$rb" --data-dir "$new" --out "$rout" >"$work/stdout" 2>"$work/err"
check "run as rulo-backup.sh, the backup succeeds and names its files rulo-*" '[ $? -eq 0 ] && [ "$(ls "$rout" | sed "s/-[0-9]\{8\}T[0-9]\{6\}Z\..*//" | sort | tr "\n" " ")" = "rulo-data rulo-keys rulo-volumes " ] && [ -z "$(grep "^$rout/" "$work/stdout" | grep -v "^$rout/rulo-")" ]'
rdata=$(ls "$rout"/rulo-data-*.tar.gz)
rvols=$(ls "$rout"/rulo-volumes-*.tar.gz)
rkeys=$(ls "$rout"/rulo-keys-*.tar)
check "the data file holds rulo.db" 'tar -tzf "$rdata" | grep -qx "data/rulo.db" && ! tar -tzf "$rdata" | grep -q hub.key'
check "the volumes file holds both prefixes, each loop read off either label set" 'tar -xzOf "$rvols" manifest.tsv | grep -qx "rulo-ws-d${tab}loop-d${tab}name-d" && tar -xzOf "$rvols" manifest.tsv | grep -qx "spool-ws-e${tab}loop-e${tab}name-e"'
check "a workstation running on its loop's spool-ws-* volume under the new name is stopped and started" 'grep -qx "stop rulo-ws-e" "$STUB/log" && grep -qx "start rulo-ws-e" "$STUB/log"'
check "with only rulo-workstation built, the volumes are read through it" '[ "$(cat "$STUB/image")" = rulo-workstation ]'

mkdir "$work/out-timer"
bash "$sb" --data-dir "$new" --out "$work/out-timer" >"$work/stdout" 2>"$work/err"
check "a timer still calling spool-backup.sh backs up a renamed hub, volumes of both prefixes, under the old names" '[ $? -eq 0 ] && ls "$work/out-timer" | grep -q "^spool-data-" && ls "$work/out-timer" | grep -q "^spool-keys-" && tar -xzOf "$(ls "$work/out-timer"/spool-volumes-*.tar.gz)" manifest.tsv | grep -q "^rulo-ws-d${tab}" && tar -tzf "$(ls "$work/out-timer"/spool-data-*.tar.gz)" | grep -qx "data/rulo.db"'

# Onto a fresh host: the new restore reads the new files, and the files a
# v0.9 spool-backup.sh wrote, above.
mv "$STUB/volumes" "$work/rulo-volumes"
mkdir "$STUB/volumes"
bash "$rr" --data "$rdata" --volumes "$rvols" --keys "$rkeys" --data-dir "$work/new-dst" >/dev/null 2>"$work/err"
check "rulo-restore.sh round-trips a rulo backup" '[ $? -eq 0 ] && diff -r "$new" "$work/new-dst" && diff -r "$work/rulo-volumes/rulo-ws-d/data" "$STUB/volumes/rulo-ws-d/data" && diff -r "$work/rulo-volumes/spool-ws-e/data" "$STUB/volumes/spool-ws-e/data"'
check "each restored volume carries both label sets" '(for v in rulo-ws-d spool-ws-e; do l=${v#*-ws-}; for k in rulo spool; do [ "$(cat "$STUB/volumes/$v/$k.loop.id")" = "loop-$l" ] && [ "$(cat "$STUB/volumes/$v/$k.loop.name")" = "name-$l" ] || exit 1; done; done)'
mv "$STUB/volumes" "$work/rulo-restored"
mkdir "$STUB/volumes"
bash "$rr" --data "$data" --volumes "$vols" --keys "$keys" --data-dir "$work/old-dst" >/dev/null 2>"$work/err"
check "rulo-restore.sh restores a backup spool-backup.sh took, data, keys and volumes" '[ $? -eq 0 ] && [ -f "$work/old-dst/spool.db" ] && [ -f "$work/old-dst/hub.key" ] && diff -r "$work/old-volumes/spool-ws-b/data" "$STUB/volumes/spool-ws-b/data" && [ "$(cat "$STUB/volumes/spool-ws-c/rulo.loop.id")" = c ]'
unset STUB_IMAGES

# --keep counts the backups of both names as one history (ADR-0074).
mixed=$work/out-mixed
mkdir "$mixed"
for n in 1 2; do
	: >"$mixed/spool-data-2026010${n}T000000Z.tar.gz"
	: >"$mixed/spool-keys-2026010${n}T000000Z.tar"
done
: >"$mixed/rulo-data-20260103T000000Z.tar.gz"
: >"$mixed/rulo-keys-20260103T000000Z.tar"
: >"$mixed/spool-volumes-20260103T000000Z.tar.gz"
bash "$rb" --data-dir "$new" --out "$mixed" --no-volumes --keep 2 >"$work/stdout" 2>"$work/err"
check "--keep 2 keeps the new backup and the newest before it, whichever name it carries" '[ $? -eq 0 ] && [ "$(ls "$mixed" | grep -c "^spool-\(data\|keys\)-")" = 0 ] && [ -f "$mixed/rulo-data-20260103T000000Z.tar.gz" ] && [ -f "$mixed/spool-volumes-20260103T000000Z.tar.gz" ] && [ "$(ls "$mixed" | grep -c "^rulo-data-")" = 2 ]'

# The data directory each name defaults to, as the hub picks it.
home=$work/home
mkdir -p "$home/.spool" "$work/out-home"
printf 'old' >"$home/.spool/spool.db"
env -u RULO_DATA_DIR -u SPOOL_DATA_DIR HOME="$home" bash "$rb" --out "$work/out-home" --no-volumes >"$work/stdout" 2>"$work/err"
check "with only ~/.spool there, the backup reads it" '[ $? -eq 0 ] && tar -tzf "$(sed -n 1p "$work/stdout")" | grep -qx "data/spool.db"'
mkdir -p "$home/.rulo"
printf 'new' >"$home/.rulo/rulo.db"
rm -f "$work/out-home"/*
env -u RULO_DATA_DIR -u SPOOL_DATA_DIR HOME="$home" bash "$rb" --out "$work/out-home" --no-volumes >"$work/stdout" 2>"$work/err"
check "with ~/.rulo there, the backup reads it" '[ $? -eq 0 ] && tar -tzf "$(sed -n 1p "$work/stdout")" | grep -qx "data/rulo.db"'
rm -f "$work/out-home"/*
RULO_DATA_DIR=$new SPOOL_DATA_DIR=$home/.spool HOME="$home" bash "$rb" --out "$work/out-home" --no-volumes >"$work/stdout" 2>"$work/err"
check "RULO_DATA_DIR wins over SPOOL_DATA_DIR" '[ $? -eq 0 ] && tar -tzf "$(sed -n 1p "$work/stdout")" | grep -qx "data/files/a.txt"'
rm -f "$work/out-home"/*
env -u RULO_DATA_DIR SPOOL_DATA_DIR=$home/.spool HOME="$home" bash "$rb" --out "$work/out-home" --no-volumes >"$work/stdout" 2>"$work/err"
check "SPOOL_DATA_DIR is still read" '[ $? -eq 0 ] && tar -tzf "$(sed -n 1p "$work/stdout")" | grep -qx "data/spool.db"'

# The runbook runs restore with sudo while the hub runs as its own user, so
# what root restores must stay readable by the data directory's owner.
if sudo -n true 2>/dev/null; then
	sudo -n bash "$sr" --data "$data" --keys "$keys" --data-dir "$work/asroot" --no-volumes >/dev/null 2>&1
	check "restore run as root leaves every file to the data directory's owner" \
		'[ $? -eq 0 ] && [ -z "$(find "$work/asroot" ! -user "$(id -un)")" ]'
else
	echo "skip restore run as root: no passwordless sudo"
fi

if [ "$failures" -gt 0 ]; then
	printf '%d failed\n' "$failures"
	exit 1
fi
echo "all passed"
