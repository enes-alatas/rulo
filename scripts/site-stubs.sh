#!/usr/bin/env bash
# Builds the redirect stubs that keep the docs site's old links working
# (ADR-0074 D5) into OUT, which must be absolute and new or empty.
#
#   scripts/site-stubs.sh SITE OUT
#
# SITE is a built Pages tree, as scripts/site-pages.sh writes it (the root
# and /next/). The site moved from enes-alatas.github.io/spool/ to the
# address site/hugo.yaml names, keeping its page paths. Old binaries and
# old pages link under /spool/, so OUT holds what the owner's user site,
# the repository enes-alatas.github.io, serves; copy it into that
# repository's checkout. OUT is never that checkout: the script refuses a
# directory that holds anything, so a checkout's .git and the site's other
# pages are never touched. It writes:
#   spool/<page>/index.html  for every page in SITE: sends the reader to the
#                            same page at the new address, keeping the
#                            #anchor an old binary's link names
#   404.html                 any other path under /spool/ goes to the same
#                            path at the new address; anything else is a
#                            plain not-found page. It is the 404 of the
#                            whole user site, replacing any it had.
# Each stub redirects in script, which keeps the anchor, with a refresh
# without one for a reader that runs no script, and a link besides.
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
usage='usage: site-stubs.sh SITE OUT'
site=${1:?$usage}
out=${2:?$usage}
case $out in /*) ;; *) echo "site-stubs: OUT must be absolute, not $out" >&2; exit 2 ;; esac
[ -f "$site/index.html" ] || { echo "site-stubs: $site holds no built site (no index.html)" >&2; exit 2; }

base=$(sed -n 's|^baseURL: *||p' site/hugo.yaml)
case $base in https://*/) ;; *) echo "site-stubs: hugo.yaml's baseURL $base is not an https://…/ address" >&2; exit 2 ;; esac

if [ -e "$out" ] && [ -n "$(ls -A "$out")" ]; then
	echo "site-stubs: $out is not empty; give a new or empty directory and copy what it writes into the user site" >&2
	exit 2
fi
mkdir -p "$out/spool"

# stub PATH writes the stub for the page at PATH under the old /spool/.
stub() {
	local path=$1 to=$base$1
	mkdir -p "$out/spool/$path"
	cat > "$out/spool/$path/index.html" <<-EOF
		<!doctype html>
		<html lang="en">
		<meta charset="utf-8">
		<title>Moved to $to</title>
		<link rel="canonical" href="$to">
		<meta name="robots" content="noindex">
		<script>location.replace("$to" + location.hash)</script>
		<meta http-equiv="refresh" content="0; url=$to">
		<p>The Rulo docs have moved: <a href="$to">$to</a></p>
		</html>
	EOF
}

count=0
while IFS= read -r -d '' page; do
	path=${page#"$site"/}
	path=${path%index.html}
	# Hugo's paths are lowercase slugs; anything else would be written into
	# the stub's markup and script unescaped, so it is refused.
	[[ $path =~ ^([a-z0-9._-]+/)*$ ]] || { echo "site-stubs: refusing the page path '$path'" >&2; exit 1; }
	stub "$path"
	count=$((count + 1))
done < <(find "$site" -name index.html -print0 | sort -z)

cat > "$out/404.html" <<-EOF
	<!doctype html>
	<html lang="en">
	<meta charset="utf-8">
	<title>Not found</title>
	<meta name="robots" content="noindex">
	<script>
	  if (location.pathname.startsWith("/spool/"))
	    location.replace("$base" + location.pathname.slice("/spool/".length) + location.search + location.hash)
	</script>
	<p>Nothing is here. The Rulo docs are at <a href="$base">$base</a></p>
	</html>
EOF

echo "site-stubs: $count pages under /spool/ now send readers to $base"
