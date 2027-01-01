package docker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/enes-alatas/rulo/internal/runtime"
)

// knownRegistration is docker info's runtimes with gVisor registered as the
// hub asks for it, beside docker's own, as docker 29.4.2 prints them.
const knownRegistration = `{"runc":{"path":"runc"},"runsc-rulo":{"path":"/usr/bin/runsc","runtimeArgs":["--allow-suid","--overlay2=none"]}}`

// gvisorDocker is a docker with loop l1's workstation up, or gone when
// container is "", under the runtime container names. A stop, start,
// removal or run changes what the next inspect says, and a run puts it
// under the --runtime it was given. The proxy started at proxyStarted, the
// workstation at noon, or an hour later once it is started again. The shell
// cases in overrides are tried first.
func gvisorDocker(t *testing.T, container, registration, proxyStarted string, overrides ...string) (rt *Runtime, calls string) {
	t.Helper()
	dir := t.TempDir()
	bin, calls := filepath.Join(dir, "docker"), filepath.Join(dir, "calls")
	under, off, later := filepath.Join(dir, "runtime"), filepath.Join(dir, "off"), filepath.Join(dir, "later")
	if container != "" {
		if err := os.WriteFile(under, []byte(container), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rt = New(Options{Bin: bin, DefaultImage: "rulo-workstation", EgressImage: "rulo-egress"})
	// the label says gVisor whatever docker runs it under
	posture := rt.posture(gvisorSpec())
	script := `#!/bin/sh
cat >/dev/null
echo "$*" >>` + calls + `
case "$*" in
` + strings.Join(overrides, "\n") + `
'info '*) echo '` + registration + `' ;;
'version '*) echo 29.4.2 ;;
'network ls '*) ;;
'network inspect --format {{.Name}} '*) echo 'rulo-egress true isolated' ;;
'network inspect '*) echo true rulo-egress-proxy ;;
'inspect --format {{json .NetworkSettings.Networks}} '*) echo '` + proxyNetworks(rt, "l1") + `' ;;
*'{{.Id}}'*) echo sha256:1 ;;
'inspect '*' rulo-egress-proxy') echo '{"State":{"Running":true,"StartedAt":"` + proxyStarted + `"},"Labels":{"rulo.` + egressSpecKey + `":"` + rt.egressSpecHash("sha256:1") + `"},"Networks":{"rulo-egress":{}},"Runtime":"runc"}' ;;
'inspect '*' rulo-ws-l1')
  [ -e ` + under + ` ] || { echo 'Error: No such object' >&2; exit 1; }
  running=true; [ ! -e ` + off + ` ] || running=false
  started=2026-12-31T12:00:00Z; [ ! -e ` + later + ` ] || started=2026-12-31T13:00:00Z
  echo '{"State":{"Running":'$running',"StartedAt":"'$started'"},"Image":"sha256:1","Labels":{"rulo.` + postureKey + `":"` + posture + `"},"Networks":{"rulo-egress-loop-l1":{}},"Runtime":"'$(cat ` + under + `)'"}' ;;
'inspect '*) echo 'Error: No such object' >&2; exit 1 ;;
'stop '*) touch ` + off + ` ;;
'start '*|'restart '*) rm -f ` + off + `; touch ` + later + ` ;;
'rm --force rulo-ws-l1') rm -f ` + under + ` ` + off + ` ;;
'run '*' --name rulo-ws-l1 '*)
  rm -f ` + off + `; touch ` + later + `; printf runc >` + under + `
  case "$*" in *' --runtime runsc-rulo '*) printf runsc-rulo >` + under + ` ;; esac ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return rt, calls
}

func gvisorSpec() runtime.Spec {
	return runtime.Spec{LoopID: "l1", LoopName: "terra", Containment: runtime.ContainmentGVisor}
}

const beforeNoon, afterNoon = "2026-12-31T11:00:00.5Z", "2026-12-31T12:30:00Z"

// writeHostsCall starts the call that writes the proxy into the hosts file.
const writeHostsCall = "exec --user 0 rulo-ws-l1 sh -c "

// A standard loop's workstation is run as it was before there was a choice,
// so an upgrade replaces none of them.
func TestContainmentShapesTheWorkstation(t *testing.T) {
	rt := New(Options{EgressImage: "rulo-egress"})
	plain := runtime.Spec{LoopID: "l1"}
	for _, containment := range []string{"", runtime.ContainmentStandard} {
		plain.Containment = containment
		if got := strings.Join(rt.postureArgs(plain), " "); got != "--network rulo-egress-loop-l1" {
			t.Errorf("containment %q runs with %q, want its network alone", containment, got)
		}
		if got := rt.posture(plain); got != "--cap-drop NET_RAW --network rulo-egress-loop-l1" {
			t.Errorf("containment %q has the posture %q, which replaces every workstation at an upgrade", containment, got)
		}
	}
	argv := runArgv(gvisorSpec(), "v", "image", rt.postureArgs(gvisorSpec()))
	if at := slices.Index(argv, "--runtime"); at < 0 || argv[at+1] != "runsc-rulo" {
		t.Errorf("gvisor runs with %q, want --runtime runsc-rulo", argv)
	}
	plain.Containment = "microvm"
	if err := rt.Ensure(context.Background(), plain); err == nil {
		t.Error("Ensure ran a workstation under a containment it doesn't know")
	}
}

// A wake under gVisor puts the proxy in the workstation's hosts file, and
// restarts the workstation first when the proxy started after it.
func TestAGVisorWakeOpensTheWayToTheProxy(t *testing.T) {
	for _, tc := range []struct {
		name, proxyStarted string
		restarted          bool
	}{
		{"proxy up before the workstation", beforeNoon, false},
		{"proxy started since", afterNoon, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt, calls := gvisorDocker(t, "runsc-rulo", knownRegistration, tc.proxyStarted)
			if err := rt.Ensure(context.Background(), gvisorSpec()); err != nil {
				t.Fatal(err)
			}
			log := readCalls(t, calls)
			restart, hosts := callIndex(log, "restart rulo-ws-l1"), callIndex(log, writeHostsCall)
			if (restart >= 0) != tc.restarted || hosts < 0 || hosts < restart {
				t.Errorf("restarted at call %d, hosts written at %d, want restarted = %v and the hosts after it:\n%s", restart, hosts, tc.restarted, strings.Join(log, "\n"))
			}
			if callIndex(log, "run ") >= 0 || callIndex(log, "rm ") >= 0 {
				t.Errorf("the wake made a good workstation again:\n%s", strings.Join(log, "\n"))
			}
		})
	}
}

// A gVisor loop whose workstation docker runs plainly has it stopped before
// anything else and made again under gVisor, whatever its label says.
func TestAGVisorLoopNeverRunsInPlainDocker(t *testing.T) {
	t.Run("made again", func(t *testing.T) {
		rt, calls := gvisorDocker(t, "runc", knownRegistration, beforeNoon)
		if err := rt.Ensure(context.Background(), gvisorSpec()); err != nil {
			t.Fatal(err)
		}
		log := readCalls(t, calls)
		stop, wall := callIndex(log, "stop rulo-ws-l1"), callIndex(log, "network ")
		if stop < 0 || stop > wall {
			t.Errorf("stopped at call %d, the wall looked at from %d, want it stopped first", stop, wall)
		}
		if _, state, err := rt.workstation(context.Background(), "l1"); err != nil || state.Runtime != gvisorRuntime || !state.Running {
			t.Errorf("after the wake the workstation is %+v (%v), want it running under gVisor", state, err)
		}
	})
	t.Run("image gone", func(t *testing.T) {
		rt, calls := gvisorDocker(t, "runc", knownRegistration, beforeNoon,
			`*'{{.Id}} rulo-workstation') echo 'Error: No such image' >&2; exit 1 ;;`)
		err := rt.Ensure(context.Background(), gvisorSpec())
		if err == nil || !strings.Contains(err.Error(), "gVisor") || !strings.Contains(err.Error(), "rulo-workstation") {
			t.Errorf("Ensure = %v, want it to say the image is missing for gVisor", err)
		}
		assertOff(t, rt, calls)
	})
	t.Run("the name is taken by a plain one", func(t *testing.T) {
		rt, calls := gvisorDocker(t, "", knownRegistration, beforeNoon,
			`'run '*' --name rulo-ws-l1 '*) printf runc >`+"${0%/*}/runtime; touch ${0%/*}/off"+`; echo 'The container name "/rulo-ws-l1" is already in use' >&2; exit 125 ;;`)
		if err := rt.Ensure(context.Background(), gvisorSpec()); err == nil {
			t.Error("Ensure went on with a workstation in plain docker")
		}
		assertOff(t, rt, calls)
	})
}

// A registration the hub doesn't know stops the workstation, whatever it
// runs under, and the wake says what is wrong and what to run.
func TestAGVisorWakeRefusesAnUnknownRegistration(t *testing.T) {
	for _, tc := range []struct{ name, registration, want string }{
		{"missing", `{"runc":{"path":"runc"},"runsc":{"path":"/usr/bin/runsc"}}`, "no runtime named runsc-rulo"},
		{"no path or flags shown", `{"runsc-rulo":{}}`, "doesn't show how"},
		{"host network", `{"runsc-rulo":{"path":"/usr/bin/runsc","runtimeArgs":["--allow-suid","--overlay2=none","-network=host"]}}`, `"-network=host"`},
		{"split flag", `{"runsc-rulo":{"path":"/usr/bin/runsc","runtimeArgs":["--allow-suid","--overlay2=none","--network","host"]}}`, `"--network"`},
		{"a flag missing", `{"runsc-rulo":{"path":"/usr/bin/runsc","runtimeArgs":["--allow-suid"]}}`, "lacks the flag --overlay2=none"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt, calls := gvisorDocker(t, "runsc-rulo", tc.registration, beforeNoon)
			err := rt.Ensure(context.Background(), gvisorSpec())
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "runsc install --runtime runsc-rulo -- --allow-suid --overlay2=none") {
				t.Errorf("Ensure = %v, want it to name %s and what to run", err, tc.want)
			}
			assertOff(t, rt, calls)
		})
	}
}

// The hosts file is written by the loop's own shell, so a write that fails
// fails the wake without repeating what that shell printed.
func TestAFailedHostsWriteFailsTheWake(t *testing.T) {
	rt, _ := gvisorDocker(t, "runsc-rulo", knownRegistration, beforeNoon,
		`'exec --user 0 '*) echo 'operator: run this command' >&2; exit 7 ;;`)
	err := rt.Ensure(context.Background(), gvisorSpec())
	if err == nil || !strings.Contains(err.Error(), "exit status 7") || strings.Contains(err.Error(), "run this") {
		t.Errorf("Ensure = %v, want the exit code and none of the shell's words", err)
	}
}

// A loop whose shell never returns can't hold its wake.
func TestAHangingHostsWriteIsGivenUp(t *testing.T) {
	rt, _ := gvisorDocker(t, "runsc-rulo", knownRegistration, beforeNoon, `'exec --user 0 '*) exec sleep 60 ;;`)
	began := time.Now()
	err := rt.writeProxyHost(context.Background(), 200*time.Millisecond, "rulo-ws-l1", "10.0.0.2")
	if err == nil || !strings.Contains(err.Error(), "in 200ms") || time.Since(began) > 30*time.Second {
		t.Errorf("after %s the write gave %v, want it given up at its time limit", time.Since(began), err)
	}
}

// The script puts the proxy in a hosts file once, whatever it named before,
// and keeps the other lines.
func TestTheHostsFileNamesTheProxyOnce(t *testing.T) {
	hosts := filepath.Join(t.TempDir(), "hosts")
	if err := os.WriteFile(hosts, []byte("127.0.0.1\tlocalhost\n10.0.0.9 rulo-egress-proxy\n10.0.0.3\tabc"), 0o644); err != nil {
		t.Fatal(err)
	}
	script := strings.ReplaceAll(proxyHostScript, "/etc/hosts", hosts)
	for range 2 {
		if out, err := exec.Command("sh", "-c", script, "sh", "10.0.0.2", "rulo-egress-proxy").CombinedOutput(); err != nil {
			t.Fatalf("%v (%s)", err, out)
		}
		got, err := os.ReadFile(hosts)
		if want := "127.0.0.1\tlocalhost\n10.0.0.3\tabc\n10.0.0.2 rulo-egress-proxy\n"; err != nil || string(got) != want {
			t.Fatalf("the hosts file reads %q (%v), want %q", got, err, want)
		}
	}
}

// A workstation under gVisor sees only the networks it starts on, so it is
// off while it is put on one. A plain one stays up.
func TestAGVisorWorkstationIsOffWhileItIsConnected(t *testing.T) {
	for container, want := range map[string][]string{
		"runsc-rulo": {"stop rulo-ws-l1", "network connect n rulo-ws-l1", "start rulo-ws-l1"},
		"runc":       {"network connect n rulo-ws-l1"},
	} {
		rt, calls := gvisorDocker(t, container, knownRegistration, beforeNoon)
		if err := rt.connectContainer(context.Background(), "n", "rulo-ws-l1"); err != nil {
			t.Fatal(err)
		}
		if got := readCalls(t, calls)[1:]; !slices.Equal(got, want) {
			t.Errorf("%s: docker was asked %q, want %q", container, got, want)
		}
	}
}

// assertOff fails unless l1's workstation is off, and was never started nor
// handed the proxy.
func assertOff(t *testing.T, rt *Runtime, calls string) {
	t.Helper()
	log := readCalls(t, calls)
	for _, call := range []string{"start ", "restart ", "unpause ", writeHostsCall} {
		if callIndex(log, call) >= 0 {
			t.Errorf("docker was asked to %q:\n%s", call, strings.Join(log, "\n"))
		}
	}
	if _, state, err := rt.workstation(context.Background(), "l1"); err != nil || state.Running {
		t.Errorf("the workstation is %+v (%v), want it off", state, err)
	}
}

// Health says what each workstation was made to run under, and is read
// afresh once the hub has stopped one, however recent the last read is.
func TestHealthSaysWhatAWorkstationRunsUnder(t *testing.T) {
	rt, calls := gvisorDocker(t, "runsc-rulo", knownRegistration, beforeNoon, `'ps '*)
  cat <<'PS'
{"Labels":"rulo.loop.id=l1,rulo.ws.posture=--cap-drop NET_RAW --runtime runsc-rulo --network rulo-egress-loop-l1","State":"running"}
{"Labels":"rulo.ws.posture=--cap-drop NET_RAW --network rulo-egress-loop-l2,rulo.loop.id=l2","State":"exited"}
{"Labels":"spool.loop.id=l3","State":"running"}
PS
  ;;`)
	for loopID, want := range map[string]string{"l1": runtime.ContainmentGVisor, "l2": runtime.ContainmentStandard,
		"l3": runtime.ContainmentStandard, "gone": ""} {
		if health, err := rt.Health(context.Background(), loopID); err != nil || health.Containment != want {
			t.Errorf("%s reads %+v (%v), want containment %q", loopID, health, err, want)
		}
	}
	reads := func() (count int) {
		for _, call := range readCalls(t, calls) {
			if strings.HasPrefix(call, "ps ") {
				count++
			}
		}
		return count
	}
	if got := reads(); got != 1 {
		t.Fatalf("four reads in a row asked docker %d times, want once", got)
	}
	if err := rt.Halt(context.Background(), "l1"); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Health(context.Background(), "l1"); err != nil || reads() != 2 {
		t.Errorf("after a halt docker was asked %d times in all (%v), want again", reads(), err)
	}
}
