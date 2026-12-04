package docker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os/exec"
	"strings"

	"github.com/enes-alatas/spool/internal/claude"
	"github.com/enes-alatas/spool/internal/runtime"
)

// auxHome is the HOME inside a container run outside a loop's turns, for
// alias resolution and the login check: under /tmp, which the image's loop
// user can write, and gone with the container.
const auxHome = "/tmp/rulo-aux"

// resolveLifetime is how long a resolution container may live, enforced
// inside it by coreutils timeout (ADR-0018 requires coreutils). A hub
// stopped mid-run cannot remove its container, and the CLI in it would retry
// a refused connection forever; this ends it, and the hub's next sweep
// (sweepResolveLeftovers) removes the stopped container.
const resolveLifetime = "60"

// resolveLabel marks resolution containers, so that one a stopped hub left
// behind can be found and removed.
const resolveLabel = labelPrefix + "resolve=1"

// resolveBaseURL is the only API the run is told of. The container has no
// network but its own loopback, and nothing listens on the discard port
// there, so any request the CLI makes is refused before it is sent.
const resolveBaseURL = "http://127.0.0.1:9"

// ResolveModel runs the default image's claude with model in a throwaway
// container that has no network at all (ADR-0033), and returns the id its
// init reports. Nothing can leave the container, whatever the CLI tries.
func (rt *Runtime) ResolveModel(ctx context.Context, model string) (string, error) {
	args, err := claude.ResolveArgs(model)
	if err != nil {
		return "", err
	}
	suffix := make([]byte, 6)
	if _, err := rand.Read(suffix); err != nil {
		return "", err
	}
	rt.sweepOnce.Do(func() { rt.sweepResolveLeftovers(ctx) })
	name := "rulo-resolve-" + hex.EncodeToString(suffix)
	argv := []string{"run", "--pull=never", "-i", "--name", name, "--network", "none", "--cap-drop", "NET_RAW", "--label", resolveLabel}
	for _, kv := range claude.AuxEnv("", auxHome, resolveBaseURL) {
		argv = append(argv, "-e", kv) // synthetic values only: nothing here is a secret
	}
	argv = append(argv, "--workdir", "/tmp", rt.defaultImage, "timeout", resolveLifetime, "claude")
	argv = append(argv, args...)

	cmd := exec.Command(rt.bin, argv...)
	cmd.SysProcAttr = runtime.ChildAttr()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return "", err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("docker run %s: %w", name, err)
	}
	defer func() {
		// Killing the client leaves the container running (ADR-0018),
		// so the container is removed by name. With no --rm this is its
		// only remover, so rm -f returns once the container is gone; a
		// daemon removal already under way would make it return at once,
		// with the container still listed (#910).
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_, _ = rt.command(context.Background(), queryTimeout, "rm", "-f", name)
	}()
	return claude.ResolvedModel(ctx, claude.Attach(stdin, stdout, stderr))
}

// sweepResolveLeftovers removes resolution containers a stopped hub left
// behind: stopped by resolveLifetime, or created but never started. Only
// stopped ones older than any run could be are taken, so a run another hub
// on this daemon has in flight is left alone. Best effort, once per hub.
func (rt *Runtime) sweepResolveLeftovers(ctx context.Context) {
	rt.pruneLabelled(ctx, resolveLabel)
}

// pruneLabelled removes the stopped containers older than five minutes
// that carry label, or the label a hub before the rename gave them.
func (rt *Runtime) pruneLabelled(ctx context.Context, label string) {
	legacy := legacyLabelPrefix + strings.TrimPrefix(label, labelPrefix) // until 1.1 (ADR-0074)
	for _, each := range []string{label, legacy} {
		_, _ = rt.command(ctx, queryTimeout, "container", "prune", "--force",
			"--filter", "label="+each, "--filter", "until=5m")
	}
}
