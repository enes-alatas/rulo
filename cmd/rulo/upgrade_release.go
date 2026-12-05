package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/user"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

// goPlatform is the release archive's platform part for this build, which
// is also the host's: the upgrade runs the binary the unit runs.
func goPlatform() string { return runtime.GOOS + "_" + runtime.GOARCH }

// download gets a release the way the Upgrade page does by hand (ADR-0057): the
// archive and SHA256SUMS over HTTPS into a fresh 0700 directory,
// the sum checked, the attestation checked with gh where it can be, and
// only spool, spool-hook, spool-github and the backup and restore scripts
// taken out of the archive.
func (up *upgrader) download(ctx context.Context, p plan) (candidate, error) {
	tag := p.tag
	if tag == "" {
		latest, err := up.latestRelease(ctx)
		if err != nil {
			return candidate{}, err
		}
		tag = latest
	}
	dir, err := os.MkdirTemp("", "rulo-upgrade-")
	if err != nil {
		return candidate{}, err
	}
	cand := candidate{version: tag, cleanup: func() { _ = os.RemoveAll(dir) }}
	// a release carries the rulo archive, and the spool one until 1.1; a
	// release from before the rename carries only the spool one (ADR-0074)
	base := up.releaseBase + "/download/" + tag + "/"
	var prog, name, archive string
	for _, try := range []string{newName, oldName} {
		prog, name = try, try+"_"+tag+"_"+up.platform
		archive = filepath.Join(dir, name+".tar.gz")
		up.printf("%s upgrade: downloading %s", runName(), base+name+".tar.gz")
		err = up.fetch(ctx, base+name+".tar.gz", archive, maxArchive)
		if !errors.Is(err, errNoAsset) {
			break
		}
	}
	if err != nil {
		if errors.Is(err, errNoAsset) {
			err = noArchive(tag, newName+"_"+tag+"_"+up.platform)
		}
		return cand, err
	}
	sums := filepath.Join(dir, "SHA256SUMS")
	if err := up.fetch(ctx, base+"SHA256SUMS", sums, 64<<10); err != nil {
		return cand, err
	}
	if err := checkSum(archive, sums); err != nil {
		return cand, err
	}
	if err := up.attest(ctx, archive); err != nil {
		return cand, err
	}
	if err := extractRelease(archive, name, prog, dir); err != nil {
		return cand, err
	}
	cand.spool, cand.hook = filepath.Join(dir, prog), filepath.Join(dir, prog+"-hook")
	if _, err := os.Stat(filepath.Join(dir, prog+"-github")); err == nil {
		cand.github = filepath.Join(dir, prog+"-github")
	}
	// a release that carries its scripts has them installed (#1583)
	backup, restore := filepath.Join(dir, prog+"-backup.sh"), filepath.Join(dir, prog+"-restore.sh")
	if _, err := os.Stat(backup); err == nil {
		if _, err := os.Stat(restore); err == nil {
			cand.backup, cand.restore = backup, restore
		}
	}
	cand.pulls = make([]string, 2)
	return cand, nil
}

var errNoAsset = errors.New("no such release asset")

func (up *upgrader) latestRelease(ctx context.Context) (string, error) {
	var release struct {
		TagName string `json:"tag_name"`
	}
	if err := up.getJSON(ctx, up.apiBase+"/repos/"+upgradeRepo+"/releases/latest", &release); err != nil {
		return "", fmt.Errorf("finding the latest release: %w", err)
	}
	if !releaseTag.MatchString(release.TagName) {
		return "", fmt.Errorf("the latest release's tag %q isn't vX.Y.Z", release.TagName)
	}
	return release.TagName, nil
}

// fetch writes url's body to dst, refusing one over limit bytes.
func (up *upgrader) fetch(ctx context.Context, url, dst string, limit int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := up.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return fmt.Errorf("%s: %w", url, errNoAsset)
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("%s answered %s", url, resp.Status)
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, io.LimitReader(resp.Body, limit+1))
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err == nil && n > limit {
		err = fmt.Errorf("%s is over %d bytes", url, limit)
	}
	return err
}

// checkSum refuses an archive whose SHA-256 isn't the one SHA256SUMS
// names for it.
func checkSum(archive, sums string) error {
	raw, err := os.ReadFile(sums)
	if err != nil {
		return err
	}
	want := ""
	for line := range strings.SplitSeq(string(raw), "\n") {
		sum, file, ok := strings.Cut(strings.TrimSpace(line), " ")
		if ok && strings.TrimLeft(strings.TrimSpace(file), "*") == filepath.Base(archive) {
			want = sum
		}
	}
	if want == "" {
		return fmt.Errorf("SHA256SUMS names no %s", filepath.Base(archive))
	}
	in, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer in.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, in); err != nil {
		return err
	}
	if got := hex.EncodeToString(hash.Sum(nil)); got != want {
		return fmt.Errorf("refusing %s: its SHA-256 is %s, and SHA256SUMS says %s", filepath.Base(archive), got, want)
	}
	return nil
}

// attest runs `gh attestation verify` on the archive as the operator who
// ran sudo, with their GitHub login, never root's. Without gh, a sudo user
// or a login the attestation is unchecked: a warning, or a refusal with
// --require-attestation (ADR-0057, operator decision of 2026-10-16). So is
// it with a gh older than 2.49, which has no attestation command (#1338):
// a gh that can't check is no failed check, and is told apart from one.
func (up *upgrader) attest(ctx context.Context, archive string) error {
	unchecked := func(why, fix string) error {
		if up.requireAttestation {
			return fmt.Errorf("the release's attestation can't be checked (%s), and --require-attestation asks for it. Fix: %s", why, fix)
		}
		up.printf("%s upgrade: warning: the release's attestation is unchecked (%s). The checksum catches a broken download, not a swapped release. Fix: %s", runName(), why, fix)
		return nil
	}
	gh, err := up.lookGh()
	if err != nil {
		return unchecked("gh isn't installed", "install gh (cli.github.com)")
	}
	// a hub with no unit is upgraded as its own user, the operator, whose
	// gh login this is (#1311); otherwise gh runs as the sudo user
	runGh := func(args ...string) error {
		_, err := up.host.Run(ctx, hostCmd{Name: gh, Args: args})
		return err
	}
	who, loginFix := "you", "`gh auth login`"
	if !up.asSelf() {
		operator := up.getenv("SUDO_USER")
		if operator == "" || operator == "root" {
			return unchecked("no SUDO_USER to run gh as", "run it as `sudo "+runName()+" upgrade` from your own account")
		}
		account, err := user.Lookup(operator)
		if err != nil {
			return unchecked("SUDO_USER "+operator+" isn't a user here", "run it through sudo from your own account")
		}
		env := []string{"HOME=" + account.HomeDir, "PATH=/usr/local/bin:/usr/bin:/bin"}
		runGh = func(args ...string) error {
			_, err := up.host.Run(ctx, hostCmd{User: operator, Env: env, Name: gh, Args: args})
			return err
		}
		who, loginFix = operator, "`gh auth login`, as "+operator
	}
	if err := runGh("auth", "status"); err != nil {
		return unchecked("gh has no GitHub login for "+who, loginFix)
	}
	if err := runGh("attestation", "--help"); err != nil {
		return unchecked("this gh is older than 2.49 and has no `gh attestation`",
			"install a current gh from cli.github.com's apt repository ("+docsWithUpgrade+")")
	}
	verify := archive
	if !up.asSelf() {
		// the sudo user can't read root's download directory
		dir, err := sharedCopy(archive)
		if err != nil {
			return err
		}
		defer func() { _ = os.RemoveAll(dir) }()
		verify = filepath.Join(dir, filepath.Base(archive))
	}
	// a release is signed with the repository's name when it was built:
	// enes-alatas/spool before the rename, enes-alatas/rulo after, both
	// this owner's (ADR-0074; until 1.1)
	err = nil
	for _, repo := range attestedRepos {
		if err = runGh("attestation", "verify", verify, "--repo", repo); err == nil {
			break
		}
	}
	if err != nil {
		return fmt.Errorf("refusing the release: its attestation doesn't verify as %s: %w", strings.Join(attestedRepos, " or "), err)
	}
	up.printf("%s upgrade: the release's attestation verifies", runName())
	return nil
}

// extractRelease takes prog, prog-hook and prog-github, regular files at
// the top of the archive's one directory, and the backup and restore
// scripts under its scripts/, into dir; prog is rulo or spool, the name the
// archive's files carry (ADR-0074). Any entry that climbs out, is absolute,
// or is a link, any of them doubled, and prog or prog-hook missing, is a
// refusal. A release from before #1054 has no spool-github.
func extractRelease(archive, name, prog, dir string) error {
	in, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer in.Close()
	unzipped, err := gzip.NewReader(in)
	if err != nil {
		return fmt.Errorf("reading %s: %w", filepath.Base(archive), err)
	}
	want := map[string]string{name + "/" + prog: prog, name + "/" + prog + "-hook": prog + "-hook", name + "/" + prog + "-github": prog + "-github",
		name + "/scripts/" + prog + "-backup.sh": prog + "-backup.sh", name + "/scripts/" + prog + "-restore.sh": prog + "-restore.sh"}
	got := map[string]bool{}
	entries := tar.NewReader(unzipped)
	for {
		header, err := entries.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("reading %s: %w", filepath.Base(archive), err)
		}
		clean := path.Clean(header.Name)
		if path.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, "../") {
			return fmt.Errorf("refusing %s: entry %q is outside the archive", filepath.Base(archive), header.Name)
		}
		switch header.Typeflag {
		case tar.TypeReg, tar.TypeDir:
		default:
			return fmt.Errorf("refusing %s: entry %q is not a file or a directory", filepath.Base(archive), header.Name)
		}
		file, wanted := want[clean]
		if !wanted || header.Typeflag != tar.TypeReg {
			continue
		}
		if got[file] {
			return fmt.Errorf("refusing %s: it holds %s twice", filepath.Base(archive), file)
		}
		got[file] = true
		out, err := os.OpenFile(filepath.Join(dir, file), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
		if err != nil {
			return err
		}
		n, err := io.Copy(out, io.LimitReader(entries, maxArchive+1))
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
		if err == nil && n > maxArchive {
			err = fmt.Errorf("%s is over %d bytes", file, maxArchive)
		}
		if err != nil {
			return err
		}
	}
	for _, file := range want {
		// the helper and the scripts came later than the archive (#1054, #1583)
		if !got[file] && file != prog+"-github" && file != prog+"-backup.sh" && file != prog+"-restore.sh" {
			return fmt.Errorf("refusing %s: it holds no %s/%s", filepath.Base(archive), name, file)
		}
	}
	return nil
}

// noArchive is the refusal for a release with no archive for this
// platform. Only a tag before v0.6.0 is known to ship none; any other
// 404 is a tag not released yet, or one that doesn't ship this platform.
func noArchive(tag, name string) error {
	var major, minor int
	if _, err := fmt.Sscanf(tag, "v%d.%d.", &major, &minor); err == nil && major == 0 && minor < 6 {
		return fmt.Errorf("release %s ships no %s.tar.gz: releases before v0.6.0 carry no binaries, so build it with `--from-source`, or upgrade to `main`", tag, name)
	}
	return fmt.Errorf("release %s has no %s.tar.gz: the tag may not be released yet, or the release may not ship this platform", tag, name)
}
