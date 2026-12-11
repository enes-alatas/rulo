#!/usr/bin/env bash
# Prints the Images section a release's notes end with (#1902). The tag's
# publish job appends it to the notes; a dry run's build job writes it to
# its step summary, so a candidate's notes are read before the tag.
#
# The rulo images come first and `rulo images` is the command named, since
# nothing a reader sees after 1.0 says the old name (ADR-0074). The same
# images under the old names follow for a hub upgraded from v0.9, which
# pulls those until 1.1 (#1891). The line introducing them names who they
# are for and gives no command.
#
# Reads WORKSTATION, EGRESS (the old names), RULO_WORKSTATION, RULO_EGRESS
# and CLAUDE_CODE. A dry run publishes no images, so an empty reference is
# printed as a placeholder there; on a tag, an empty one is an error.
set -euo pipefail

ref() {
	local value=$1 name=$2
	if [ -n "$value" ]; then
		printf '%s' "$value"
	elif [ "${GITHUB_EVENT_NAME:-}" = push ]; then
		echo "release-notes-images: no digest for $name; a release's notes name the images it published" >&2
		exit 1
	else
		printf 'ghcr.io/enes-alatas/%s@sha256:… (set on a tag)' "$name"
	fi
}

rulo_workstation=$(ref "${RULO_WORKSTATION:-}" rulo-workstation)
rulo_egress=$(ref "${RULO_EGRESS:-}" rulo-egress)
workstation=$(ref "${WORKSTATION:-}" spool-workstation)
egress=$(ref "${EGRESS:-}" spool-egress)

printf '## Images\n\n`rulo images` prints how to fetch them. By digest:\n\n- `%s`\n- `%s`\n\nA hub upgraded from v0.9 pulls the same images under their old names:\n\n- `%s`\n- `%s`\n\nThe workstation image runs Claude Code %s.\n' \
	"$rulo_workstation" "$rulo_egress" "$workstation" "$egress" "${CLAUDE_CODE:?CLAUDE_CODE is the CLI the workstation image pins}"
