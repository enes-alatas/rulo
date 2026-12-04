package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
)

const (
	testWorkstationRef = "ghcr.io/example/spool-workstation@sha256:1111"
	testEgressRef      = "ghcr.io/example/spool-egress@sha256:2222"
)

func withReleaseImages(t *testing.T, workstation, egress string) {
	t.Helper()
	oldWorkstation, oldEgress := releaseWorkstationImage, releaseEgressImage
	releaseWorkstationImage, releaseEgressImage = workstation, egress
	t.Cleanup(func() { releaseWorkstationImage, releaseEgressImage = oldWorkstation, oldEgress })
}

// A release build prints a pull by digest and a tag to the local name for
// each image, the names the hub runs by default (ADR-0052).
func TestImagesPrintsAPullAndATagForEachImage(t *testing.T) {
	withReleaseImages(t, testWorkstationRef, testEgressRef)
	var stdout, stderr bytes.Buffer
	if code := imagesCommand(oldName, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	for _, want := range []string{
		"docker pull " + testWorkstationRef + "\n",
		"docker tag " + testWorkstationRef + " spool-workstation\n",
		"docker pull " + testEgressRef + "\n",
		"docker tag " + testEgressRef + " spool-egress\n",
	} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("stdout lacks %q:\n%s", want, stdout.String())
		}
	}
}

// What a release prints on stdout is what `spool upgrade` reads from a
// candidate: the parser here takes it, and so does v0.6.0's, which allows
// no comment line (#1149). The header goes to stderr.
func TestImagesStdoutIsWhatAnUpgradeReads(t *testing.T) {
	withReleaseImages(t, testWSRef, testEgRef)
	for _, name := range []string{newName, oldName} {
		var stdout, stderr bytes.Buffer
		if code := imagesCommand(name, nil, &stdout, &stderr); code != 0 {
			t.Fatalf("%s: exit %d, stderr %q", name, code, stderr.String())
		}
		if got, err := parseImages(stdout.String()); err != nil || len(got) != 2 {
			t.Fatalf("%s: parseImages(stdout) = %v, %v", name, got, err)
		}
		if strings.Contains(stdout.String(), "#") {
			t.Errorf("%s: stdout holds a comment, which v0.6.0's upgrade refuses:\n%s", name, stdout.String())
		}
		if !strings.Contains(stderr.String(), "# The images") {
			t.Errorf("%s: stderr lacks the header: %q", name, stderr.String())
		}
	}
}

// Run as spool, a build prints exactly what a v0.9 upgrader accepts: the
// old package names and tags, and no line naming rulo, which it refuses
// before installing anything (ADR-0074). Run as rulo, it pulls
// the same digests from the rulo packages and tags them rulo-*.
func TestImagesFollowTheNameTheBinaryIsRunAs(t *testing.T) {
	withReleaseImages(t, testWorkstationRef, testEgressRef)
	for _, tc := range []struct{ name, other, want string }{
		{oldName, newName, "docker pull ghcr.io/example/spool-workstation@sha256:1111\n" +
			"docker tag ghcr.io/example/spool-workstation@sha256:1111 spool-workstation\n" +
			"docker pull ghcr.io/example/spool-egress@sha256:2222\n" +
			"docker tag ghcr.io/example/spool-egress@sha256:2222 spool-egress\n"},
		{newName, oldName, "docker pull ghcr.io/example/rulo-workstation@sha256:1111\n" +
			"docker tag ghcr.io/example/rulo-workstation@sha256:1111 rulo-workstation\n" +
			"docker pull ghcr.io/example/rulo-egress@sha256:2222\n" +
			"docker tag ghcr.io/example/rulo-egress@sha256:2222 rulo-egress\n"},
	} {
		var stdout, stderr bytes.Buffer
		if code := imagesCommand(tc.name, nil, &stdout, &stderr); code != 0 {
			t.Fatalf("%s: exit %d, stderr %q", tc.name, code, stderr.String())
		}
		if stdout.String() != tc.want {
			t.Errorf("run as %s, stdout:\n%s\nwant:\n%s", tc.name, stdout.String(), tc.want)
		}
		if strings.Contains(stdout.String(), tc.other+"-") {
			t.Errorf("run as %s, stdout names %s's images", tc.name, tc.other)
		}
	}
}

// With no flag naming it, a hub runs the image of the name it is run as
// when that one is on the host, the other name's when only that one is,
// and otherwise its own, as the backup script picks (ADR-0074).
func TestDefaultImagePrefersTheRunNamesAndFallsBackToTheOthers(t *testing.T) {
	for _, tc := range []struct {
		name   string
		onHost []string
		want   string
	}{
		{"its own there", []string{"rulo-egress", "spool-egress"}, "rulo-egress"},
		{"only the other's there", []string{"spool-egress"}, "spool-egress"},
		{"neither there", nil, "rulo-egress"},
	} {
		got := defaultImage("rulo-egress", "spool-egress", func(image string) bool { return slices.Contains(tc.onHost, image) })
		if got != tc.want {
			t.Errorf("%s: defaultImage = %s, want %s", tc.name, got, tc.want)
		}
	}
}

// The egress default keeps spool-egress while it is on the host, whatever
// the run name, so the wall's names never move under a running fleet
// until #1808 parts them from the image's name.
func TestDefaultEgressImageKeepsSpoolEgressWhileItIsThere(t *testing.T) {
	for _, tc := range []struct {
		runAs  string
		onHost []string
		want   string
	}{
		{newName, []string{"rulo-egress", "spool-egress"}, "spool-egress"},
		{newName, []string{"rulo-egress"}, "rulo-egress"},
		{newName, nil, "rulo-egress"},
		{oldName, []string{"rulo-egress"}, "rulo-egress"},
		{oldName, nil, "spool-egress"},
	} {
		got := defaultEgressImage(tc.runAs, func(image string) bool { return slices.Contains(tc.onHost, image) })
		if got != tc.want {
			t.Errorf("run as %s with %v: defaultEgressImage = %s, want %s", tc.runAs, tc.onHost, got, tc.want)
		}
	}
}

func TestReleaseImageForKeepsTheDigest(t *testing.T) {
	for _, tc := range []struct{ ref, name, want string }{
		{"ghcr.io/o/spool-egress@sha256:2222", newName, "ghcr.io/o/rulo-egress@sha256:2222"},
		{"ghcr.io/o/spool-egress@sha256:2222", oldName, "ghcr.io/o/spool-egress@sha256:2222"},
		{"ghcr.io/o/rulo-workstation@sha256:1111", oldName, "ghcr.io/o/spool-workstation@sha256:1111"},
		{"ghcr.io/spool-org/spool-egress@sha256:2222", newName, "ghcr.io/spool-org/rulo-egress@sha256:2222"},
		{"ghcr.io/o/other@sha256:3333", newName, "ghcr.io/o/other@sha256:3333"},
		{"spool-egress", newName, "spool-egress"},
	} {
		if got := releaseImageFor(tc.ref, tc.name); got != tc.want {
			t.Errorf("releaseImageFor(%q, %s) = %q, want %q", tc.ref, tc.name, got, tc.want)
		}
	}
}

// A build from source names no images, and says where its images come from
// instead of printing commands that would fetch nothing.
func TestImagesFromASourceBuildPointsAtMakeImage(t *testing.T) {
	withReleaseImages(t, "", "")
	var stdout, stderr bytes.Buffer
	if code := imagesCommand(oldName, nil, &stdout, &stderr); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if stdout.Len() != 0 || !strings.Contains(stderr.String(), "make image") {
		t.Fatalf("stdout %q, stderr %q; want nothing, and make image", stdout.String(), stderr.String())
	}
}

func TestLogImageSource(t *testing.T) {
	cases := []struct {
		name    string
		release string
		digests []string
		err     error
		want    string
	}{
		{"the release's image", testWorkstationRef, []string{"other@sha256:9", testWorkstationRef}, nil, "is this release's"},
		{"the release's image pulled under the other name", testWorkstationRef, []string{"ghcr.io/example/rulo-workstation@sha256:1111"}, nil, "is this release's"},
		{"a local build", testWorkstationRef, nil, nil, "is not this release's"},
		{"no image", testWorkstationRef, nil, errors.New("no such image"), ""},
		{"a source build", "", []string{testWorkstationRef}, nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withReleaseImages(t, tc.release, testEgressRef)
			var out bytes.Buffer
			log := slog.New(slog.NewTextHandler(&out, nil))
			logImageSource(context.Background(), log, oldName, "spool-workstation", func(context.Context, string) ([]string, error) {
				return tc.digests, tc.err
			})
			if tc.want == "" {
				if out.Len() != 0 {
					t.Fatalf("logged %q, want nothing", out.String())
				}
				return
			}
			if !strings.Contains(out.String(), tc.want) || !strings.Contains(out.String(), "sha256:1111") {
				t.Fatalf("logged %q, want %q and the release's digest", out.String(), tc.want)
			}
		})
	}
}
