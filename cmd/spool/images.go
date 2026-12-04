package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"path"
	"slices"
	"strings"

	"github.com/enes-alatas/spool/internal/version"
)

// The images a release was built with, each a registry reference by digest
// (ADR-0052), set by scripts/release-build.sh. A build from
// source leaves them empty: its images are the ones `make image` builds.
var (
	releaseWorkstationImage string
	releaseEgressImage      string
)

// The names the hub runs its images under, whoever built them: a release's
// image is tagged with one after its pull, and `make image` builds them.
// name is the name the hub is run as, rulo or spool (nameOf); defaultImage
// says which of the two names' images a hub without image flags runs.
func workstationImageFor(name string) string { return name + "-workstation" }

func egressImageFor(name string) string { return name + "-egress" }

// defaultImage is the image a hub runs where its command line names none,
// picked as the backup script picks its own: own, the image named for the
// name the hub is run as, when it is on the host; other, the other name's,
// when only that one is; and otherwise own, so the missing-image hint names
// it. A v0.9 upgrade tags only spool-* and installs at the unit's own path,
// and nameOf answers rulo for a binary named spool-hub, so without the
// fallback such a hub would wake every loop on an image that isn't there.
func defaultImage(own, other string, onHost func(image string) bool) string {
	if onHost(own) {
		return own
	}
	if onHost(other) { // until 1.1 (ADR-0074)
		return other
	}
	return own
}

// defaultEgressImage is defaultImage for the egress proxy, except that
// spool-egress wins whenever it is on the host. The wall's network and
// proxy names still come from the egress image's name, so a default that
// moved to rulo-egress under a running fleet would build a second wall and
// leave the workstations on the first one with a proxy the hub no longer
// updates. A fresh rulo host, with no spool-egress, still gets rulo-egress.
func defaultEgressImage(runAs string, onHost func(image string) bool) string {
	if old := egressImageFor(oldName); onHost(old) { // until the wall's names leave the image (#1808)
		return old
	}
	return defaultImage(egressImageFor(runAs), egressImageFor(otherName(runAs)), onHost)
}

// releaseImageFor is a release image's reference under name's package. A
// release pushes each digest under both package names until 1.1
// (ADR-0074), so run as rulo the build pulls …/rulo-workstation@…, and run
// as spool the …/spool-workstation@… a v0.9 upgrader accepts and no other.
// A reference under neither product's name is kept as it is.
func releaseImageFor(ref, name string) string {
	repo, digest, ok := strings.Cut(ref, "@")
	if !ok {
		return ref
	}
	dir, base := path.Split(repo)
	for _, product := range []string{newName, oldName} { // until 1.1 (ADR-0074)
		if image, ok := strings.CutPrefix(base, product+"-"); ok {
			return dir + name + "-" + image + "@" + digest
		}
	}
	return ref
}

// imagesCommand is `rulo images`: the commands that put this build's
// release images on the host. It prints them rather than running them,
// because the hub never pulls (ADR-0052): fetching is the
// operator's step, done where they can see it. name is the name the binary
// is run as, and the images are pulled and tagged under that name alone: a
// v0.9 upgrader refuses any other line (ADR-0074).
func imagesCommand(name string, args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		fmt.Fprintf(stderr, "%s images: takes no arguments, got %q\n", name, args[0])
		return 2
	}
	if releaseWorkstationImage == "" || releaseEgressImage == "" {
		fmt.Fprintf(stderr, "%s images: this build names no release images, so it was built from source.\n"+
			"Build the images in the checkout with `make image`.\n", name)
		return 1
	}
	// The header goes to stderr, so stdout is the commands alone: a
	// `spool upgrade` run by v0.6.0 reads a candidate's stdout with no
	// comment line allowed (#1149), and `spool images | sh` still shows it.
	fmt.Fprintf(stderr, "# The images %s was built with (ADR-0052). Each is pulled by digest,\n"+
		"# which is its check, and tagged with the name the hub runs.\n", version.Resolve(buildVersion, buildCommit, buildTime).Version)
	for _, image := range []struct{ release, local string }{
		{releaseImageFor(releaseWorkstationImage, name), workstationImageFor(name)},
		{releaseImageFor(releaseEgressImage, name), egressImageFor(name)},
	} {
		fmt.Fprintf(stdout, "docker pull %s\ndocker tag %s %s\n", image.release, image.release, image.local)
	}
	return 0
}

// logImageSource says whether the workstation image the hub will run is
// its release's. A local build is as legitimate, the newest Claude Code
// CLI included (#304), so this is information, not a warning: it answers
// "which image is this fleet on" from the log. The digest decides, not the
// package: an image pulled under either name is the release's (ADR-0074).
func logImageSource(ctx context.Context, log *slog.Logger, name, image string, repoDigests func(context.Context, string) ([]string, error)) {
	if releaseWorkstationImage == "" {
		return
	}
	digests, err := repoDigests(ctx, image)
	if err != nil {
		return // no daemon or no image: the runtime's own checks report that
	}
	release := digestOf(releaseWorkstationImage)
	if slices.ContainsFunc(digests, func(reference string) bool { return digestOf(reference) == release }) {
		log.Info("workstation image is this release's", "image", image, "release", release)
		return
	}
	log.Info("workstation image is not this release's: a local build, or another release's",
		"image", image, "release", release, "hint", name+" images")
}

// digestOf is the sha256:… part of a reference by digest.
func digestOf(reference string) string {
	if _, digest, ok := strings.Cut(reference, "@"); ok {
		return digest
	}
	return reference
}
