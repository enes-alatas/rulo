package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/enes-alatas/spool/internal/egress"
	"github.com/enes-alatas/spool/internal/runtime"
)

// fakeDocker is a docker CLI that logs each call's subcommand in a file and
// fails while a second file exists. The proxy it inspects is on no loop
// network.
func fakeDocker(t *testing.T) (bin, calls, failing string) {
	t.Helper()
	dir := t.TempDir()
	bin, calls, failing = filepath.Join(dir, "docker"), filepath.Join(dir, "calls"), filepath.Join(dir, "failing")
	script := "#!/bin/sh\ncat >/dev/null\necho \"$1\" >>" + calls + "\n[ ! -e " + failing + " ] || exit 1\n" +
		"[ \"$1\" = inspect ] && echo '{}'\nexit 0\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, calls, failing
}

// countCalls counts the copies into the proxy fakeDocker was asked for.
func countCalls(t *testing.T, calls string) int {
	t.Helper()
	data, err := os.ReadFile(calls)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(data), "cp\n")
}

// proxyNetworks is the proxy's networks as docker inspect gives them, with
// an address on the loop network of each of loopIDs.
func proxyNetworks(rt *Runtime, loopIDs ...string) string {
	networks := map[string]map[string]string{rt.egressNetwork(): {"IPAddress": "10.8.0.2"}}
	for i, loopID := range loopIDs {
		networks[rt.loopNetwork(loopID)] = map[string]string{"IPAddress": fmt.Sprintf("10.9.%d.2", i)}
	}
	out, _ := json.Marshal(networks)
	return string(out)
}

func setFailing(t *testing.T, failing string, fail bool) {
	t.Helper()
	var err error
	if fail {
		err = os.WriteFile(failing, nil, 0o644)
	} else {
		err = os.Remove(failing)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// The operator's extra hosts reach the proxy through its file, without
// recreating it: applied once a copy lands, not before. A hub copies
// nothing before its own first wake has written the file, since the proxy
// may be another hub's (#542).
func TestFleetEgressAppliesThroughTheFile(t *testing.T) {
	bin, calls, failing := fakeDocker(t)
	rt := New(Options{Bin: bin, EgressImage: "spool-egress"})
	ctx := context.Background()
	if err := rt.SetFleetEgress(ctx, []string{"pkg.example"}); err != nil {
		t.Fatal(err)
	}
	if got := countCalls(t, calls); got != 0 || !rt.FleetEgressApplied().IsZero() {
		t.Fatalf("before the first wake: %d copies, applied %v; want none", got, rt.FleetEgressApplied())
	}
	if err := rt.catchUpEgressFile(ctx); err != nil {
		t.Fatal(err)
	}
	if rt.FleetEgressApplied().IsZero() {
		t.Fatal("not applied after the first wake's copy")
	}

	setFailing(t, failing, true)
	if err := rt.SetFleetEgress(ctx, []string{"pkg.example", "tracker.example"}); err == nil {
		t.Fatal("want the failed copy's error")
	}
	if !rt.FleetEgressApplied().IsZero() {
		t.Error("applied after a failed copy")
	}
	setFailing(t, failing, false)
	if err := rt.catchUpEgressFile(ctx); err != nil {
		t.Fatal(err)
	}
	if rt.FleetEgressApplied().IsZero() {
		t.Fatal("not applied after the next wake's copy")
	}

	before := countCalls(t, calls)
	if err := rt.SetFleetEgress(ctx, []string{"pkg.example", "tracker.example"}); err != nil {
		t.Fatal(err)
	}
	if got := countCalls(t, calls); got != before {
		t.Errorf("setting the list it holds copied %d more times, want none", got-before)
	}
	if err := rt.catchUpEgressFile(ctx); err != nil || countCalls(t, calls) != before {
		t.Errorf("catching up a proxy that holds the list copied again (%v)", err)
	}
	if err := rt.SetFleetEgress(ctx, []string{"pkg.example"}); err != nil {
		t.Fatal(err)
	}
	if rt.FleetEgressApplied().IsZero() {
		t.Error("not applied after a change that copied")
	}
	if got := countCalls(t, calls); got != before+1 {
		t.Errorf("a change copied %d times, want 1", got-before)
	}
}

// A wake of a workstation that already runs copies the fleet's hosts into
// a proxy that already runs, as the first docker wake of a hub run whose
// workstations all survived from the last one is (#657). Before, only a
// provision ensured the wall, so such a hub never wrote the file, and a
// host added on Settings never reached the proxy.
func TestAWakeOfARunningWorkstationCatchesUpTheProxy(t *testing.T) {
	dir := t.TempDir()
	bin, calls := filepath.Join(dir, "docker"), filepath.Join(dir, "calls")
	rt := New(Options{Bin: bin, EgressImage: "spool-egress"})
	// a docker whose every container runs from its image as built now, the
	// proxy on this hub's spec
	script := "#!/bin/sh\ncat >/dev/null\necho \"$*\" >>" + calls + "\n" +
		"case \"$*\" in\n" +
		"'network inspect '*) echo true ;;\n" +
		"'inspect --format {{json .NetworkSettings.Networks}} '*) echo '" + proxyNetworks(rt, "survivor") + "' ;;\n" +
		"*'.State'*) echo '{\"State\":{\"Running\":true},\"Image\":\"sha256:1\",\"Labels\":{\"" + legacyLabelPrefix + postureKey + "\":\"" + rt.posture(runtime.Spec{LoopID: "survivor"}) + "\",\"" + legacyLabelPrefix + egressSpecKey + "\":\"" + rt.egressSpecHash("sha256:1") + "\"}}' ;;\n" +
		"*'{{.Id}}'*) echo sha256:1 ;;\n" +
		"esac\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := rt.SetFleetEgress(ctx, []string{"uploads.example"}); err != nil {
		t.Fatal(err)
	}
	if !rt.FleetEgressApplied().IsZero() {
		t.Fatal("applied before any wake of this hub run")
	}
	if err := rt.Ensure(ctx, runtime.Spec{LoopID: "survivor"}); err != nil {
		t.Fatal(err)
	}
	if rt.FleetEgressApplied().IsZero() {
		data, _ := os.ReadFile(calls)
		t.Fatalf("a wake of a running workstation left the fleet's hosts unapplied; docker was called with:\n%s", data)
	}
}

// copyingDocker is a docker CLI whose proxy is on the networks the file
// networks holds, and which keeps the last tar copied into it in copied.
// It fails while failing exists.
func copyingDocker(t *testing.T) (bin, networks, copied, failing string) {
	t.Helper()
	dir := t.TempDir()
	bin, networks, copied, failing = filepath.Join(dir, "docker"), filepath.Join(dir, "networks"),
		filepath.Join(dir, "copied.tar"), filepath.Join(dir, "failing")
	script := "#!/bin/sh\n[ ! -e " + failing + " ] || exit 1\n" +
		"case \"$*\" in\n" +
		"'cp '*) cat >" + copied + " ;;\n" +
		"'inspect --format {{json .NetworkSettings.Networks}} '*) cat " + networks + " ;;\n" +
		"*) cat >/dev/null ;;\n" +
		"esac\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, networks, copied, failing
}

// copiedFile is the proxy's file in the last tar copyingDocker took.
func copiedFile(t *testing.T, copied string) egress.ProxyFile {
	t.Helper()
	data, err := os.ReadFile(copied)
	if err != nil {
		t.Fatal(err)
	}
	reader := tar.NewReader(bytes.NewReader(data))
	if _, err := reader.Next(); err != nil {
		t.Fatal(err)
	}
	var file egress.ProxyFile
	if err := json.NewDecoder(reader).Decode(&file); err != nil {
		t.Fatal(err)
	}
	return file
}

// The proxy's file names every loop network the proxy is on, at its
// address there, with the loop's team's hosts (#1737). A change of a team's
// hosts is copied at once. A wake fails rather than run a workstation the
// file doesn't name, as when the copy fails, and a removed loop network
// leaves the file.
func TestTheProxysFileNamesEveryLoopWithItsTeamsHosts(t *testing.T) {
	bin, networks, copied, failing := copyingDocker(t)
	rt := New(Options{Bin: bin, EgressImage: "spool-egress"})
	ctx := context.Background()
	onNetworksOf := func(loopIDs ...string) {
		t.Helper()
		if err := os.WriteFile(networks, []byte(proxyNetworks(rt, loopIDs...)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	onNetworksOf("l1", "l2")
	if err := rt.SetFleetEgress(ctx, []string{"fleet.example"}); err != nil {
		t.Fatal(err)
	}
	if err := rt.SetTeamEgress(ctx, map[string][]string{"l1": {"red.example"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(copied); err == nil {
		t.Fatal("copied into a proxy before this hub run's first wake")
	}
	if err := rt.catchUpEgressFile(ctx); err != nil {
		t.Fatal(err)
	}
	want := egress.ProxyFile{Fleet: []string{"fleet.example"}, Loops: []egress.ProxyLoop{
		{Address: "10.9.0.2", ID: "l1", Team: []string{"red.example"}},
		{Address: "10.9.1.2", ID: "l2"},
	}}
	if got := copiedFile(t, copied); !reflect.DeepEqual(got, want) {
		t.Fatalf("the first wake's file = %+v, want %+v", got, want)
	}

	if err := rt.SetTeamEgress(ctx, map[string][]string{"l1": {"red.example", "blue.example"}}); err != nil {
		t.Fatal(err)
	}
	if got := copiedFile(t, copied).Loops[0].Team; !slices.Equal(got, []string{"red.example", "blue.example"}) {
		t.Errorf("after red's hosts changed, l1's team hosts = %v, want both", got)
	}

	if err := rt.nameLoopInEgressFile(ctx, "l3"); err == nil {
		t.Error("a wake of a loop whose network the proxy isn't on passed")
	}
	onNetworksOf("l1", "l2", "l3")
	rt.egressFileMoved()
	if err := rt.nameLoopInEgressFile(ctx, "l3"); err != nil {
		t.Fatal(err)
	}
	if got := copiedFile(t, copied).Loops; len(got) != 3 || got[2].ID != "l3" {
		t.Errorf("after l3's network was joined, the file names %+v", got)
	}

	wide, wideAt := rt.TeamEgressApplied()
	if wideAt.IsZero() || !slices.Equal(wide["l1"], []string{"red.example", "blue.example"}) {
		t.Fatalf("the team hosts applied = %v at %v, want l1's two", wide, wideAt)
	}
	setFailing(t, failing, true)
	if err := rt.SetTeamEgress(ctx, map[string][]string{"l1": {"red.example"}}); err == nil {
		t.Error("a narrowing whose copy failed passed")
	}
	if applied, at := rt.TeamEgressApplied(); !at.Equal(wideAt) || !slices.Equal(applied["l1"], wide["l1"]) {
		t.Errorf("after a failed narrowing the team hosts applied = %v at %v, want the wider list still", applied, at)
	}
	rt.egressFileMoved()
	if err := rt.nameLoopInEgressFile(ctx, "l1"); err == nil {
		t.Error("a wake whose file couldn't be copied passed")
	}
	setFailing(t, failing, false)

	onNetworksOf("l1", "l3")
	if err := rt.forgetEgressLoop(ctx); err != nil {
		t.Fatal(err)
	}
	for _, loop := range copiedFile(t, copied).Loops {
		if loop.ID == "l2" {
			t.Errorf("the file still names l2 after its network went: %+v", loop)
		}
	}
}
