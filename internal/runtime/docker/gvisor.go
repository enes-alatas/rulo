package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/enes-alatas/rulo/internal/runtime"
)

// gvisorRuntime is the name an operator registers gVisor under with docker
// for Rulo's workstations (ADR-0077): a name of its own, so its flags are
// ours to check and another tool's gVisor keeps its own.
const gvisorRuntime = "runsc-rulo"

// gvisorFlags are the flags that registration carries, all of them and no
// others: sudo in a workstation needs the first, and tools installed
// outside the home outlive a restart by the second. Any other flag can
// weaken what gVisor holds.
var gvisorFlags = []string{"--allow-suid", "--overlay2=none"}

// gvisorRemedy is what the operator runs when the registration is missing
// or isn't the one we know.
var gvisorRemedy = "install gVisor, then run `sudo runsc install --runtime " + gvisorRuntime + " -- " + strings.Join(gvisorFlags, " ") +
	"` and `sudo systemctl reload docker`"

// ensureOnGVisor is Ensure for a loop whose containment is gvisor. No turn
// of it ever runs in plain docker: a workstation found there is stopped
// first, whatever fails after, and so is any when the registration isn't
// the one we know, since docker could start it again under that (ADR-0077).
func (rt *Runtime) ensureOnGVisor(ctx context.Context, spec runtime.Spec) error {
	_, state, err := rt.workstation(ctx, spec.LoopID)
	if err != nil && !errors.Is(err, errNotFound) {
		return err
	}
	notReady := rt.gvisorReady(ctx)
	if err == nil && state.Running && (notReady != nil || state.Runtime != gvisorRuntime) {
		slog.Default().Info("stopping a workstation that must not run as it is", "loop", spec.LoopName,
			"runs_under", state.Runtime, "wants", gvisorRuntime)
		if err := rt.Halt(ctx, spec.LoopID); err != nil {
			return errors.Join(notReady, err)
		}
	}
	if notReady != nil {
		return notReady
	}
	if err := rt.ensureWorkstation(ctx, spec); err != nil {
		return err
	}
	return rt.openWayToProxy(ctx, spec)
}

// GVisorReady says why a loop's workstation can't run under gVisor on this
// machine, for validating the choice. Each wake checks again.
func (rt *Runtime) GVisorReady(ctx context.Context) error { return rt.gvisorReady(ctx) }

// gvisorReady checks docker's registration of gVisor. A registration with
// no path is refused too: docker shows one made by runtime type that way,
// with none of its flags.
func (rt *Runtime) gvisorReady(ctx context.Context) error {
	out, err := rt.command(ctx, queryTimeout, "info", "--format", "{{json .Runtimes}}")
	if err != nil {
		return err
	}
	var registered map[string]struct {
		Path  string   `json:"path"`
		Flags []string `json:"runtimeArgs"`
	}
	if err := json.Unmarshal(out, &registered); err != nil {
		return fmt.Errorf("docker info: %w", err)
	}
	gvisor, ok := registered[gvisorRuntime]
	switch {
	case !ok:
		return fmt.Errorf("docker has no runtime named %s, which a loop under gVisor runs on: %s", gvisorRuntime, gvisorRemedy)
	case gvisor.Path == "":
		return fmt.Errorf("docker doesn't show how %s is registered, so the hub can't check its flags: %s", gvisorRuntime, gvisorRemedy)
	}
	for _, flag := range gvisor.Flags {
		if !slices.Contains(gvisorFlags, flag) {
			return fmt.Errorf("docker's runtime %s has the flag %q, which the hub doesn't accept: %s", gvisorRuntime, flag, gvisorRemedy)
		}
	}
	for _, flag := range gvisorFlags {
		if !slices.Contains(gvisor.Flags, flag) {
			return fmt.Errorf("docker's runtime %s lacks the flag %s: %s", gvisorRuntime, flag, gvisorRemedy)
		}
	}
	return nil
}

// openWayToProxy tells a workstation under gVisor where the proxy is now,
// at every wake. gVisor can't use docker's name lookup, docker writes the
// hosts file afresh at each start, and a docker restart can move the
// proxy's address.
//
// A proxy that started after the workstation may have a new hardware
// address, and gVisor goes on sending to the old one for a while, so the
// workstation is restarted first. That ends what runs in the background,
// and keeps the home and the installed tools.
func (rt *Runtime) openWayToProxy(ctx context.Context, spec runtime.Spec) error {
	if !rt.egressEnabled() {
		return nil
	}
	name, state, err := rt.workstation(ctx, spec.LoopID)
	if err != nil {
		return err
	}
	proxy, err := rt.inspectState(ctx, rt.egressContainer())
	if err != nil {
		return err
	}
	if startedAfter(proxy.StartedAt, state.StartedAt) {
		slog.Default().Info("restarting a workstation under gVisor: the egress proxy started after it", "loop", spec.LoopName)
		if _, err := rt.command(ctx, startTimeout, "restart", name); err != nil {
			return err
		}
	}
	addresses, err := rt.proxyLoopAddresses(ctx)
	if err != nil {
		return err
	}
	address := addresses[spec.LoopID]
	if address == "" {
		return fmt.Errorf("egress: the proxy has no address on loop %s's network, so its workstation has no way out", spec.LoopID)
	}
	return rt.writeProxyHost(ctx, queryTimeout, name, address)
}

// writeProxyHost puts the proxy's address in a workstation's hosts file. It
// runs the loop's own shell, as root in the sandbox, where the loop can
// already be root. So it is handed nothing secret, it has a time limit, and
// what it prints goes nowhere: a loop could print without end, or words
// meant for the operator.
func (rt *Runtime) writeProxyHost(ctx context.Context, timeout time.Duration, container, address string) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	err := exec.CommandContext(ctx, rt.bin, "exec", "--user", "0", container,
		"sh", "-c", proxyHostScript, "sh", address, rt.egressContainer()).Run()
	switch {
	case err == nil:
		return nil
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return fmt.Errorf("the workstation did not take the egress proxy's address in %s, so it has no way out", timeout)
	default:
		return fmt.Errorf("the workstation did not take the egress proxy's address, so it has no way out: %w", err)
	}
}

// proxyHostScript puts the proxy, $2, in the hosts file at the address $1,
// in place of any line that already names it. It writes the file in place:
// docker mounts it, so it can't be replaced.
const proxyHostScript = `kept=
while IFS= read -r line || [ -n "$line" ]; do
  case "$line" in *" $2") ;; *) kept="$kept$line
" ;; esac
done </etc/hosts
printf '%s%s %s\n' "$kept" "$1" "$2" >/etc/hosts`

// startedAfter reports whether docker started one container after another,
// by their StartedAt. A time it can't read counts as after: a restart too
// many costs less than a loop with no way out.
func startedAfter(one, other string) bool {
	oneAt, oneErr := time.Parse(time.RFC3339Nano, one)
	otherAt, otherErr := time.Parse(time.RFC3339Nano, other)
	return oneErr != nil || otherErr != nil || oneAt.After(otherAt)
}
