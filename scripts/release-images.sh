#!/usr/bin/env bash
# Builds the workstation and egress images for this machine's architecture,
# and on a release pushes them (ADR-0052). The release workflow
# runs it once per architecture, each on a runner of that architecture, so
# nothing is emulated. Joining the two architectures into one multi-arch
# image per name happens afterwards, in the workflow.
#
#   scripts/release-images.sh build
#   scripts/release-images.sh push <registry-prefix> <tag>
#
# `push` builds nothing: it tags the images `build` left as
# <prefix>/spool-<name>:<tag>-<arch> and pushes them. The caller logs in to
# the registry only for this step, so no registry credential is on the host
# while the build runs (#765).
# The workstation image carries the Claude Code CLI that
# docker/workstation/claude-code.version names (#1223), not the newest one
# (#304). The rest of each image still comes from what its base and apt
# serve at build time, so, unlike the binaries, two builds of one commit
# differ.
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
go=${GO:-go}
arch=$("$go" env GOARCH)

build() {
	version=$(tr -d '[:space:]' < docker/workstation/claude-code.version)
	case $version in
	*[!0-9.]* | .* | *. | *..* | "")
		echo "docker/workstation/claude-code.version holds '$version', not a version" >&2
		exit 1
		;;
	esac
	make GO="$go" CLAUDE_CODE_VERSION="$version" image
}

case ${1:-} in
build)
	build
	;;
push)
	prefix=${2:?usage: release-images.sh push <registry-prefix> <tag>}
	tag=${3:?usage: release-images.sh push <registry-prefix> <tag>}
	for name in workstation egress; do
		ref="$prefix/spool-$name:$tag-$arch"
		docker tag "spool-$name" "$ref"
		# ghcr.io sometimes refuses a push with "unknown blob" while the
		# other architecture's job pushes to the same package (#2014). A
		# push is idempotent, so it is tried again, at most three times.
		for attempt in 1 2 3; do
			if docker push --quiet "$ref"; then
				break
			elif [ "$attempt" = 3 ]; then
				exit 1
			fi
			echo "pushing $ref failed (attempt $attempt of 3); trying again" >&2
			sleep $((attempt * 15))
		done
	done
	;;
*)
	echo "usage: release-images.sh build | push <registry-prefix> <tag>" >&2
	exit 2
	;;
esac
