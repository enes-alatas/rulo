#!/usr/bin/env bash
# Exercises scripts/site-stubs.sh (ADR-0074 D5) on a small built tree: a
# stub for every page, each sending the reader to the same page at the new
# address with the anchor kept, the catch-all 404, and the refusals.
set -uo pipefail

cd "$(git rev-parse --show-toplevel)"
failures=0
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

fail() { printf 'FAIL %s\n' "$1"; failures=$((failures + 1)); }
pass() { printf 'ok   %s\n' "$1"; }
has() { if grep -qF -- "$3" "$2"; then pass "$1"; else fail "$1 (no '$3' in ${2#"$work"/})"; fi; }
lacks() { if grep -qF -- "$3" "$2" 2> /dev/null; then fail "$1 ('$3' in ${2#"$work"/})"; else pass "$1"; fi; }

base=$(sed -n 's|^baseURL: *||p' site/hugo.yaml)

# A tree as site-pages.sh writes it: the root, a nested page, and /next/.
site=$work/site
for page in '' run-a-hub/upgrade/ next/ next/guides/langfuse/; do
	mkdir -p "$site/$page"
	echo page > "$site/${page}index.html"
done
echo asset > "$site/sitemap.xml"

out=$work/out
if bash scripts/site-stubs.sh "$site" "$out" > "$work/log" 2>&1; then pass 'the stubs build'; else fail 'the stubs build'; sed 's/^/    /' "$work/log"; fi
has 'the log counts every page' "$work/log" '4 pages under /spool/'

stub=$out/spool/run-a-hub/upgrade/index.html
has 'a page has a stub at its old path' "$stub" "<link rel=\"canonical\" href=\"${base}run-a-hub/upgrade/\">"
has 'the stub keeps the anchor' "$stub" "location.replace(\"${base}run-a-hub/upgrade/\" + location.hash)"
has 'the stub works without script' "$stub" "<meta http-equiv=\"refresh\" content=\"0; url=${base}run-a-hub/upgrade/\">"
has 'the stub is kept out of search' "$stub" 'content="noindex"'
has 'the root has a stub' "$out/spool/index.html" "href=\"$base\""
has '/next/ pages have stubs' "$out/spool/next/guides/langfuse/index.html" "${base}next/guides/langfuse/"
if [ -e "$out/spool/sitemap.xml" ] || [ -e "$out/spool/sitemap.xml/index.html" ]; then fail 'only pages get stubs'; else pass 'only pages get stubs'; fi
if grep -q '^[[:space:]]' "$stub"; then fail 'the stub is written unindented'; else pass 'the stub is written unindented'; fi

has 'the 404 sends any other /spool/ path on' "$out/404.html" "location.replace(\"$base\" + location.pathname.slice(\"/spool/\".length) + location.search + location.hash)"
has 'the 404 only claims /spool/' "$out/404.html" 'location.pathname.startsWith("/spool/")'

# OUT that holds anything, a checkout of the user site above all, is
# refused and left as it was.
mkdir -p "$work/checkout/.git"
echo mine > "$work/checkout/index.html"
if bash scripts/site-stubs.sh "$site" "$work/checkout" > /dev/null 2>&1; then fail 'an OUT that is not empty is refused'; else pass 'an OUT that is not empty is refused'; fi
if [ -d "$work/checkout/.git" ] && [ "$(cat "$work/checkout/index.html")" = mine ] && [ ! -e "$work/checkout/spool" ]; then
	pass 'a refused OUT is left as it was'
else
	fail 'a refused OUT is left as it was'
fi
mkdir -p "$work/empty"
if bash scripts/site-stubs.sh "$site" "$work/empty" > /dev/null 2>&1 && [ -f "$work/empty/404.html" ]; then pass 'an empty OUT is written'; else fail 'an empty OUT is written'; fi

mkdir -p "$work/odd/a\"b"
echo page > "$work/odd/index.html"
echo page > "$work/odd/a\"b/index.html"
if bash scripts/site-stubs.sh "$work/odd" "$work/odd-out" > /dev/null 2>&1; then fail 'a page path that is no slug is refused'; else pass 'a page path that is no slug is refused'; fi
if bash scripts/site-stubs.sh "$site" relative > /dev/null 2>&1; then fail 'a relative OUT is refused'; else pass 'a relative OUT is refused'; fi
if bash scripts/site-stubs.sh "$work/none" "$work/none-out" > /dev/null 2>&1; then fail 'a SITE with no built site is refused'; else pass 'a SITE with no built site is refused'; fi

if [ "$failures" -gt 0 ]; then
	printf '\n%s check(s) failed\n' "$failures"
	exit 1
fi
printf '\nall checks passed\n'
