package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/enes-alatas/spool/internal/runtime/docker"
)

// The operator's Langfuse names the egress wall in its langfuse.env. A
// file written before the rename names the old wall, so a Langfuse brought
// up again from it lands there, and the old network can never go. The
// upgrade moves that one line to the new wall and brings Langfuse up
// again: the one operator file it edits (ADR-0074 D3, #1829).
//
// until 1.1 (ADR-0074)
const (
	langfuseService  = "langfuse-web"
	langfuseEnvName  = "langfuse.env"
	legacyNetworkKey = "SPOOL_EGRESS_NETWORK"
	networkKey       = "RULO_EGRESS_NETWORK"
	// langfuseMaxFile bounds what the upgrade reads of an operator file
	langfuseMaxFile = 1 << 20
	langfuseWait    = 10 * time.Minute
)

// langfuseMove is what the upgrade found of the operator's Langfuse.
type langfuseMove struct {
	file    string // the env file compose read
	project string
	workdir string
	configs []string
	// running: only a Langfuse that was up is brought up again; one the
	// operator stopped stays stopped, and reads the new line at its next up
	running bool
	from    string // the line it rewrites
	to      string // and what it becomes
	// skip says why the file is left as it is; "" when it moves
	skip string
}

// findLangfuse reads the langfuse-web container's compose labels for the file
// and checks the move can be made. It changes nothing. A hub with no
// Langfuse, or whose file names no wall, gets nil: nothing to say.
func (up *upgrader) findLangfuse(ctx context.Context, unit hubUnit) *langfuseMove {
	out, err := up.host.Run(ctx, hostCmd{Name: "docker", Args: []string{"ps", "-a", "--filter", "label=com.docker.compose.service=" + langfuseService, "--format", "{{.ID}}"}})
	if err != nil {
		return nil
	}
	ids := strings.Fields(out)
	switch len(ids) {
	case 0:
		return nil
	case 1:
	default:
		return &langfuseMove{skip: fmt.Sprintf("%d %s containers are on this host, so the upgrade can't tell which file is the hub's; set %s in yours by hand", len(ids), langfuseService, networkKey)}
	}
	out, err = up.host.Run(ctx, hostCmd{Name: "docker", Args: []string{"inspect", "--format", "{{.State.Running}} {{json .Config.Labels}}", ids[0]}})
	if err != nil {
		return &langfuseMove{skip: fmt.Sprintf("reading %s's labels: %v", langfuseService, err)}
	}
	running, labelsJSON, _ := strings.Cut(strings.TrimSpace(out), " ")
	var labels map[string]string
	if err := json.Unmarshal([]byte(labelsJSON), &labels); err != nil {
		return &langfuseMove{skip: fmt.Sprintf("reading %s's labels: %v", langfuseService, err)}
	}
	move := &langfuseMove{
		running: running == "true",
		project: labels["com.docker.compose.project"],
		workdir: labels["com.docker.compose.project.working_dir"],
	}
	for _, config := range strings.Split(labels["com.docker.compose.project.config_files"], ",") {
		if config = strings.TrimSpace(config); config != "" {
			move.configs = append(move.configs, move.abs(config))
		}
	}
	if move.project == "" || move.workdir == "" || len(move.configs) == 0 {
		move.skip = fmt.Sprintf("%s carries no compose project, directory or file to bring it up with; set %s in its env file by hand", langfuseService, networkKey)
		return move
	}
	for _, file := range strings.Split(labels["com.docker.compose.project.environment_file"], ",") {
		if file = strings.TrimSpace(file); filepath.Base(file) == langfuseEnvName {
			move.file = move.abs(file)
		}
	}
	if move.file == "" {
		move.file = filepath.Join(filepath.Dir(move.configs[0]), langfuseEnvName)
	}

	body, err := readOperatorFile(move.file)
	if err != nil {
		move.skip = move.unread(err)
		return move
	}
	wall, legacy := docker.WallNames(unit.EgressImage)
	var found bool
	for _, line := range strings.Split(string(body), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		switch {
		case !ok:
		case key == networkKey:
			// moved already, by an earlier upgrade or by hand
			return nil
		case key == legacyNetworkKey && !found:
			found = true
			if value != legacy {
				move.skip = fmt.Sprintf("%s names %s=%s, which isn't the old wall %s; it is left as it is, so set %s=%s yourself if that is the hub's", move.file, key, value, legacy, networkKey, wall)
				return move
			}
			move.from, move.to = line, networkKey+"="+wall
		}
	}
	if !found {
		// compose's own default is the new wall
		return nil
	}
	// a compose file from before the rename reads only the old key, so
	// the moved line would put Langfuse on its default, the old wall
	if !move.composeReadsNewKey() {
		move.skip = fmt.Sprintf("the compose file %s reads no %s yet; bring it up to the release's, then upgrade again or move the line by hand", move.configs[0], networkKey)
		return move
	}
	if _, err := up.host.Run(ctx, hostCmd{Name: "docker", Args: []string{"network", "inspect", "--format", "{{.Name}}", wall}}); err != nil {
		move.skip = fmt.Sprintf("the hub's wall %s isn't there yet; the hub joins Langfuse to it once it is, and the next upgrade moves the line", wall)
		return move
	}
	return move
}

// abs is path as compose read it, from its project directory.
func (move *langfuseMove) abs(path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(move.workdir, path)
}

func (move *langfuseMove) unread(err error) string {
	if errors.Is(err, os.ErrPermission) {
		return fmt.Sprintf("%s can't be read as you; run the upgrade under sudo to check it", move.file)
	}
	return fmt.Sprintf("%s is left as it is: %v", move.file, err)
}

func (move *langfuseMove) composeReadsNewKey() bool {
	for _, config := range move.configs {
		if body, err := readOperatorFile(config); err == nil && bytes.Contains(body, []byte(networkKey)) {
			return true
		}
	}
	return false
}

// readOperatorFile reads a file of the operator's, which root may be
// reading on a label's word: a regular file with one name, never through
// a symlink in its last element, and never more than langfuseMaxFile.
func readOperatorFile(path string) ([]byte, error) {
	opened, err := openNoFollow(path)
	if err != nil {
		return nil, err
	}
	defer opened.Close()
	info, err := opened.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || !oneName(info) {
		return nil, errors.New("not a regular file with one name")
	}
	body, err := io.ReadAll(io.LimitReader(opened, langfuseMaxFile+1))
	if err != nil {
		return nil, err
	}
	if len(body) > langfuseMaxFile {
		return nil, fmt.Errorf("larger than %d bytes", langfuseMaxFile)
	}
	return body, nil
}

// planLine is the dry run's step for move, "" for none.
func (move *langfuseMove) planLine() string {
	if move == nil {
		return ""
	}
	if move.skip != "" {
		return "leave Langfuse's env file as it is: " + move.skip
	}
	then := "then " + move.composeCmd()
	if !move.running {
		then = "and leave Langfuse stopped, as it is"
	}
	return fmt.Sprintf("once the hub answers, in %s rewrite %q as %q (the one file of yours the upgrade edits), %s; a failure here only warns", move.file, move.from, move.to, then)
}

func (move *langfuseMove) composeArgs() []string {
	args := []string{"compose", "-p", move.project, "--project-directory", move.workdir}
	for _, config := range move.configs {
		args = append(args, "-f", config)
	}
	return append(args, "--env-file", move.file, "--profile", "langfuse", "up", "-d", "--wait")
}

func (move *langfuseMove) composeCmd() string {
	return hostCmd{Name: "docker", Args: move.composeArgs()}.String()
}

// moveLangfuse runs after the new hub answers. Nothing in it rolls the
// hub back: a Langfuse left on the old wall is still joined to the new
// one by the hub at each wake (#1809), so each failure only warns.
func (up *upgrader) moveLangfuse(ctx context.Context, unit hubUnit) {
	move := up.findLangfuse(ctx, unit)
	if move == nil {
		return
	}
	if move.skip != "" {
		up.step("Langfuse's env file is left as it is: %s", move.skip)
		return
	}
	if err := rewriteLine(move.file, move.from, move.to); err != nil {
		up.step("warning: Langfuse's env file %s is left as it is: %v", move.file, err)
		return
	}
	up.step("rewrote %q as %q in %s, the one file of yours the upgrade edits", move.from, move.to, move.file)
	if !move.running {
		up.step("Langfuse was stopped, so it stays stopped; its next up reads the new line")
		return
	}
	up.step("bringing Langfuse up again: %s", move.composeCmd())
	ctx, cancel := context.WithTimeout(ctx, langfuseWait)
	defer cancel()
	if _, err := up.host.Run(ctx, hostCmd{Name: "docker", Args: move.composeArgs()}); err != nil {
		up.step("warning: Langfuse didn't come up again (%v); the hub is upgraded, so run that command yourself", err)
		return
	}
	up.step("Langfuse is up on the new wall")
}

// rewriteLine replaces the one line from with to in path, keeping every
// other byte, the file's mode and its owner, and swaps the file whole.
func rewriteLine(path, from, to string) error {
	body, err := readOperatorFile(path)
	if err != nil {
		return err
	}
	lines := strings.Split(string(body), "\n")
	hits := 0
	for i, line := range lines {
		if line == from {
			lines[i] = to
			hits++
		}
	}
	if hits != 1 {
		return fmt.Errorf("%d lines read %q, not one", hits, from)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	uid, gid, ok := fileIDs(info)
	if !ok {
		return errors.New("no owner to keep")
	}
	scratch, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(scratch.Name()) }()
	// mode and owner before the content, so no other reader ever sees it
	steps := []func() error{
		func() error { return scratch.Chmod(info.Mode().Perm()) },
		func() error { return chownIfNeeded(scratch, uid, gid) },
		func() error { _, err := scratch.WriteString(strings.Join(lines, "\n")); return err },
		scratch.Sync,
	}
	for _, step := range steps {
		if err := step(); err != nil {
			scratch.Close()
			return err
		}
	}
	if err := scratch.Close(); err != nil {
		return err
	}
	return os.Rename(scratch.Name(), path)
}

// chownIfNeeded gives scratch to uid:gid; a file already theirs, as when the
// upgrade runs as the file's own owner, needs no root.
func chownIfNeeded(scratch *os.File, uid, gid int) error {
	info, err := scratch.Stat()
	if err != nil {
		return err
	}
	if owner, group, ok := fileIDs(info); ok && owner == uid && group == gid {
		return nil
	}
	return scratch.Chown(uid, gid)
}
