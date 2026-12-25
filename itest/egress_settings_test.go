//go:build integration

package itest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/enes-alatas/rulo/internal/datadir"
	"github.com/enes-alatas/rulo/internal/store"
	"github.com/enes-alatas/rulo/internal/store/sqlite"
)

// egressSettings is GET /api/settings/egress, as much as these tests read.
type egressSettings struct {
	Enforced  bool      `json:"enforced"`
	Extra     []string  `json:"extra"`
	Flag      *[]string `json:"flag"`
	ChangedAt int64     `json:"changed_at"`
	AppliedAt int64     `json:"applied_at"`
}

// --egress-allow seeds the stored list on the first start, and the stored
// list wins from then on: a restart with another flag keeps what the
// operator edited, shows the flag beside it, and warns at the terminal,
// where an operator narrowing the flag expects it to cut a host. Adding a
// host already listed, or removing one that isn't, changes nothing (#542).
func TestEgressHostsSeedFromTheFlagOnce(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// No egress image: this hub filters nothing, so it writes into no proxy
	// another fleet on this daemon runs, and the list is still stored.
	s := startServerArgs(t, dir, "--runtime", "bare", "--egress-image", "",
		"--egress-allow", "PKG.example.dev,tracker.example:8443,pkg.example.dev")

	var seeded egressSettings
	s.mustJSON("GET", "/api/settings/egress", nil, &seeded)
	if want := []string{"pkg.example.dev", "tracker.example:8443"}; !reflect.DeepEqual(seeded.Extra, want) || seeded.Flag != nil {
		t.Fatalf("seeded view = %+v, want extra %q and no flag beside it", seeded, want)
	}
	if seeded.Enforced || seeded.AppliedAt != 0 {
		t.Fatalf("a hub without an egress image = %+v, want not enforced, never applied", seeded)
	}

	var same egressSettings
	s.mustJSON("POST", "/api/settings/egress/hosts", map[string]string{"host": "pkg.example.dev."}, &same)
	s.mustJSON("DELETE", "/api/settings/egress/hosts/"+url.PathEscape("absent.example"), nil, &same)
	if !reflect.DeepEqual(same, seeded) {
		t.Fatalf("after a duplicate add and an absent remove = %+v, want unchanged %+v", same, seeded)
	}

	var edited egressSettings
	s.mustJSON("DELETE", "/api/settings/egress/hosts/"+url.PathEscape("tracker.example:8443"), nil, &edited)
	s.mustJSON("POST", "/api/settings/egress/hosts", map[string]string{"host": ".internal.example"}, &edited)
	if want := []string{"pkg.example.dev", ".internal.example"}; !reflect.DeepEqual(edited.Extra, want) {
		t.Fatalf("edited extra = %q, want %q in the order added", edited.Extra, want)
	}
	if want := []string{"pkg.example.dev", "tracker.example:8443"}; edited.Flag == nil || !reflect.DeepEqual(*edited.Flag, want) {
		t.Fatalf("flag beside an edited list = %v, want %q", edited.Flag, want)
	}
	if strings.Contains(s.log(), "differs from the stored extra egress hosts") {
		t.Fatal("the hub that seeded the list warned that the flag differs from it")
	}
	s.stop()

	s = startServerArgs(t, dir, "--runtime", "bare", "--egress-image", "", "--egress-allow", "other.example")
	var restarted egressSettings
	s.mustJSON("GET", "/api/settings/egress", nil, &restarted)
	if !reflect.DeepEqual(restarted.Extra, edited.Extra) || restarted.ChangedAt != edited.ChangedAt {
		t.Fatalf("after a restart with another flag = %+v, want the stored %q kept", restarted, edited.Extra)
	}
	if want := []string{"other.example"}; restarted.Flag == nil || !reflect.DeepEqual(*restarted.Flag, want) {
		t.Fatalf("flag after the restart = %v, want %q", restarted.Flag, want)
	}
	if !strings.Contains(s.log(), "--egress-allow differs from the stored extra egress hosts; the stored list is in force") {
		t.Fatalf("a restart whose flag differs from the stored list must warn at the terminal; log:\n%s", s.log())
	}
	s.stop()

	// An empty flag is a flag: it shows as [] beside the stored list, and
	// warns. No flag at all shows none and says nothing.
	s = startServerArgs(t, dir, "--runtime", "bare", "--egress-image", "", "--egress-allow", "")
	var emptied egressSettings
	s.mustJSON("GET", "/api/settings/egress", nil, &emptied)
	if emptied.Flag == nil || len(*emptied.Flag) != 0 {
		t.Fatalf("flag for a hub started with an empty one = %v, want []", emptied.Flag)
	}
	if !strings.Contains(s.log(), "differs from the stored extra egress hosts") {
		t.Fatal("an empty flag beside a stored list must warn")
	}
	s.stop()

	s = startServerArgs(t, dir, "--runtime", "bare", "--egress-image", "")
	var flagless egressSettings
	s.mustJSON("GET", "/api/settings/egress", nil, &flagless)
	if flagless.Flag != nil || !reflect.DeepEqual(flagless.Extra, edited.Extra) {
		t.Fatalf("a hub started without the flag = %+v, want the stored list and no flag", flagless)
	}
	if strings.Contains(s.log(), "differs from the stored extra egress hosts") {
		t.Fatal("a hub started without the flag warned about it")
	}
}

// *.example.com is another spelling of the domain form: it is stored, shown
// and removed as .example.com, so no * is kept. An entry with a * stored
// before the hub refused one is still removed as written, without taking
// the domain rule beside it (#972).
func TestEgressHostsReadTheStarSpellingAsTheDomainForm(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s := startServerArgs(t, dir, "--runtime", "bare", "--egress-image", "", "--egress-allow", "*.Flag.example")

	var added egressSettings
	s.mustJSON("POST", "/api/settings/egress/hosts", map[string]string{"host": "*.Example.dev"}, &added)
	s.mustJSON("POST", "/api/settings/egress/hosts", map[string]string{"host": ".example.dev"}, &added)
	if want := []string{".flag.example", ".example.dev"}; !reflect.DeepEqual(added.Extra, want) {
		t.Fatalf("extra after adding both spellings = %q, want %q", added.Extra, want)
	}
	if resp, body := s.do("POST", "/api/settings/egress/hosts", map[string]string{"host": "a*b.example.dev"}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("a * inside a label = %d %s, want 400", resp.StatusCode, body)
	}
	var removed egressSettings
	s.mustJSON("DELETE", "/api/settings/egress/hosts/"+url.PathEscape("*.example.dev"), nil, &removed)
	if want := []string{".flag.example"}; !reflect.DeepEqual(removed.Extra, want) {
		t.Fatalf("extra after removing *.example.dev = %q, want %q", removed.Extra, want)
	}
	s.stop()

	db, err := sqlite.Open(datadir.DBPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	legacy, _ := json.Marshal(store.EgressHosts{Hosts: []string{"*.legacy.example", ".legacy.example"}, ChangedAt: 1})
	if err := db.Settings().Set(context.Background(), store.SettingEgressHosts, string(legacy)); err != nil {
		t.Fatal(err)
	}
	db.Close()

	s = startServerArgs(t, dir, "--runtime", "bare", "--egress-image", "")
	s.mustJSON("DELETE", "/api/settings/egress/hosts/"+url.PathEscape("*.legacy.example"), nil, &removed)
	if want := []string{".legacy.example"}; !reflect.DeepEqual(removed.Extra, want) {
		t.Fatalf("extra after removing the stored *.legacy.example = %q, want %q", removed.Extra, want)
	}
}

// An IPv4 literal is refused as an extra host in every spelling a resolver
// reads as one, as an IPv6 literal already was. One stored before the hub
// refused it permits nothing: the hub warns at boot, naming it, and it is
// removed as written (#901).
func TestEgressHostsRefuseAnIPv4Literal(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	hub := startServerArgs(t, dir, "--runtime", "bare", "--egress-image", "")
	for _, literal := range []string{"169.254.169.254", "10.0.0.1", "127.1", "2130706433", "0x7f000001", ".10.0.0.1"} {
		resp, body := hub.do("POST", "/api/settings/egress/hosts", map[string]string{"host": literal})
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "IP literal") {
			t.Errorf("adding %s = %d %s, want 400 naming an IP literal", literal, resp.StatusCode, body)
		}
	}
	hub.stop()

	db, err := sqlite.Open(datadir.DBPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	legacy, _ := json.Marshal(store.EgressHosts{Hosts: []string{"169.254.169.254", "example.com"}, ChangedAt: 1})
	if err := db.Settings().Set(context.Background(), store.SettingEgressHosts, string(legacy)); err != nil {
		t.Fatal(err)
	}
	db.Close()

	hub = startServerArgs(t, dir, "--runtime", "bare", "--egress-image", "")
	// one warning, for the literal and not the name beside it
	var warnings []string
	for _, line := range strings.Split(hub.log(), "\n") {
		if strings.Contains(line, "a stored extra egress host is refused") {
			warnings = append(warnings, line)
		}
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "169.254.169.254") {
		t.Fatalf("boot warnings = %q, want one naming the stored IP literal", warnings)
	}
	var removed egressSettings
	hub.mustJSON("DELETE", "/api/settings/egress/hosts/"+url.PathEscape("169.254.169.254"), nil, &removed)
	if want := []string{"example.com"}; !reflect.DeepEqual(removed.Extra, want) {
		t.Fatalf("extra after removing the stored literal = %q, want %q", removed.Extra, want)
	}
}

// An extra host may name a port of its own on a hub past its first start:
// it is kept in decimal, beside the same host without one, and removed as
// listed. A port that is no port changes nothing, and neither does the
// hub's own machine, by name or by a domain holding it, with a port or
// without, on the hub's list or a team's (#2022).
func TestEgressHostsTakeAPortOfTheirOwn(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	hub := startServerArgs(t, dir, "--runtime", "bare", "--egress-image", "")
	hub.stop()
	hub = startServerArgs(t, dir, "--runtime", "bare", "--egress-image", "")
	hub.mustJSON("POST", "/api/teams", map[string]any{"name": "red"}, nil)

	var added egressSettings
	for _, host := range []string{"db.example.com", "DB.example.com:05432", "db.example.com:5432", "*.example.net:8443"} {
		hub.mustJSON("POST", "/api/settings/egress/hosts", map[string]string{"host": host}, &added)
	}
	want := []string{"db.example.com", "db.example.com:5432", ".example.net:8443"}
	if !reflect.DeepEqual(added.Extra, want) {
		t.Fatalf("extra = %q, want %q", added.Extra, want)
	}

	for _, refused := range []struct{ host, why string }{
		{"db.example.com:0", "outside 1-65535"},
		{"db.example.com:65536", "outside 1-65535"},
		{"db.example.com:postgres", "not a port number"},
		{"host.docker.internal", "the hub's own machine"},
		{"host.docker.internal:", "the hub's own machine"},
		{".docker.internal", "the hub's own machine"},
		{"host.docker.internal:443", "the hub's own machine"},
		{"host.docker.internal:8080", "the hub's own machine"},
		{"HOST.docker.internal.:22", "the hub's own machine"},
		{".docker.internal:8080", "the hub's own machine"},
		{"*.host.docker.internal:8080", "the hub's own machine"},
	} {
		for _, team := range []string{"", "red"} {
			resp, body := hub.do("POST", "/api/settings/egress/hosts", map[string]string{"host": refused.host, "team": team})
			if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), `"egress_host_invalid"`) ||
				!strings.Contains(string(body), refused.why) {
				t.Errorf("adding %s to %q = %d %s, want 400 saying %q", refused.host, team, resp.StatusCode, body, refused.why)
			}
		}
	}
	var after struct {
		egressSettings
		Teams []struct {
			Extra []string `json:"extra"`
		} `json:"teams"`
	}
	hub.mustJSON("GET", "/api/settings/egress", nil, &after)
	if !reflect.DeepEqual(after.Extra, want) || len(after.Teams) != 1 || len(after.Teams[0].Extra) != 0 {
		t.Fatalf("after the refusals = %+v, want %q and no team host", after, want)
	}

	var removed egressSettings
	hub.mustJSON("DELETE", "/api/settings/egress/hosts/"+url.PathEscape("db.example.com:5432"), nil, &removed)
	if want := []string{"db.example.com", ".example.net:8443"}; !reflect.DeepEqual(removed.Extra, want) {
		t.Fatalf("extra after the remove = %q, want %q", removed.Extra, want)
	}
}

// One request adds many hosts, to the hub's list or a team's: each once,
// in the order sent, a host already listed left where it is. It is all or
// nothing: one refused entry stores none, and the answer names every
// refused one, as it was sent, with a reason that doesn't repeat it (#2028).
func TestEgressHostsAddManyAtOnce(t *testing.T) {
	t.Parallel()
	hub := startServerArgs(t, t.TempDir(), "--runtime", "bare", "--egress-image", "")
	hub.mustJSON("POST", "/api/teams", map[string]any{"name": "red"}, nil)
	hub.mustJSON("POST", "/api/teams", map[string]any{"name": "blue"}, nil)

	type settings struct {
		egressSettings
		Teams []struct {
			Team  string   `json:"team"`
			Extra []string `json:"extra"`
		} `json:"teams"`
	}
	var view settings
	five := []string{"static.crates.io", "index.crates.io", "*.Example.dev", "db.example.com:5432", "pkg.example.org"}
	hub.mustJSON("POST", "/api/settings/egress/hosts", map[string]any{"hosts": five}, &view)
	want := []string{"static.crates.io", "index.crates.io", ".example.dev", "db.example.com:5432", "pkg.example.org"}
	if !reflect.DeepEqual(view.Extra, want) {
		t.Fatalf("extra after adding five = %q, want %q", view.Extra, want)
	}

	hub.mustJSON("POST", "/api/settings/egress/hosts",
		map[string]any{"hosts": []string{"new.example", "INDEX.crates.io.", "new.example"}}, &view)
	want = append(want, "new.example")
	if !reflect.DeepEqual(view.Extra, want) {
		t.Fatalf("extra after repeats = %q, want %q", view.Extra, want)
	}

	type refusedHost struct{ Host, Reason string }
	mixed := []string{"one.example", "10.0.0.1", "two.example", "host.docker.internal:8080", "three.example", "`user@four.example`"}
	for _, team := range []string{"", "red"} {
		resp, body := hub.do("POST", "/api/settings/egress/hosts", map[string]any{"hosts": mixed, "team": team})
		var refusal struct {
			Error, Code string
			Refused     []refusedHost
		}
		if err := json.Unmarshal(body, &refusal); err != nil {
			t.Fatalf("refusal body %s: %v", body, err)
		}
		if resp.StatusCode != http.StatusBadRequest || refusal.Code != "egress_host_invalid" || len(refusal.Refused) != 3 {
			t.Fatalf("adding %q to %q = %d %s, want 400 naming three entries", mixed, team, resp.StatusCode, body)
		}
		for i, expect := range []refusedHost{
			{"10.0.0.1", "host names only"},
			{"host.docker.internal:8080", "this would open the hub's own machine"},
			{"`user@four.example`", "not a host name"},
		} {
			got := refusal.Refused[i]
			if got.Host != expect.Host || !strings.HasPrefix(got.Reason, expect.Reason) ||
				!strings.Contains(refusal.Error, `"`+strings.ReplaceAll(got.Host, "`", "'")+`": `+got.Reason) {
				t.Errorf("refused[%d] = %+v in %q, want %s and a reason starting %q, both in the error too", i, got, refusal.Error, expect.Host, expect.Reason)
			}
		}
	}
	hub.mustJSON("GET", "/api/settings/egress", nil, &view)
	if !reflect.DeepEqual(view.Extra, want) || len(view.Teams[0].Extra) != 0 {
		t.Fatalf("after the refusals = %+v, want nothing stored", view)
	}

	hub.mustJSON("POST", "/api/settings/egress/hosts",
		map[string]any{"hosts": []string{"red-one.example", "red-two.example"}, "team": "red"}, &view)
	if got := view.Teams[0].Extra; !reflect.DeepEqual(got, []string{"red-one.example", "red-two.example"}) {
		t.Errorf("red's hosts = %q, want the two added", got)
	}
	if !reflect.DeepEqual(view.Extra, want) || len(view.Teams[1].Extra) != 0 {
		t.Errorf("adding to red changed another list: %+v", view)
	}

	// neither field names a host
	if resp, body := hub.do("POST", "/api/settings/egress/hosts", map[string]any{"hosts": []string{}}); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("an add with no host = %d %s, want 400", resp.StatusCode, body)
	}
}

// One request removes many hosts from the hub's list or a team's, and no
// other list. A host already gone is skipped, and a built-in one refuses the
// whole removal, unless an admin listed it too (#2029).
func TestEgressHostsRemoveManyAtOnce(t *testing.T) {
	t.Parallel()
	hub := startServerArgs(t, t.TempDir(), "--runtime", "bare")
	hub.mustJSON("POST", "/api/teams", map[string]string{"name": "red"}, nil)
	hub.mustJSON("POST", "/api/teams", map[string]string{"name": "blue"}, nil)
	all := []string{"a.example", ".b.example", "c.example:5432", "d.example"}
	for _, team := range []string{"", "red", "blue"} {
		hub.mustJSON("POST", "/api/settings/egress/hosts", map[string]any{"hosts": all, "team": team}, nil)
	}
	want := func(when string, hubs, red, blue []string) {
		t.Helper()
		lists := hub.egressLists()
		for i, list := range [][2][]string{{lists.Extra, hubs}, {lists.Teams[0].Extra, red}, {lists.Teams[1].Extra, blue}} {
			if !slices.Equal(list[0], list[1]) {
				t.Errorf("%s: list %d of the hub's, red's and blue's = %q, want %q", when, i, list[0], list[1])
			}
		}
	}

	const remove = "/api/settings/egress/hosts/remove"
	hub.mustJSON("POST", remove, map[string]any{"hosts": []string{"a.example", "*.B.example", "c.example:5432"}}, nil)
	want("after three left the hub's list", []string{"d.example"}, all, all)
	hub.mustJSON("POST", remove, map[string]any{"hosts": []string{"a.example", "d.example"}, "team": "red"}, nil)
	want("after two left red's", []string{"d.example"}, []string{".b.example", "c.example:5432"}, all)
	hub.mustJSON("POST", remove, map[string]any{"hosts": []string{"a.example", "c.example:5432"}, "team": "red"}, nil)
	want("after one that was gone and one that wasn't", []string{"d.example"}, []string{".b.example"}, all)

	resp, body := hub.do("POST", remove, map[string]any{"hosts": []string{"d.example", "GitHub.com"}})
	var refusal struct {
		Code    string
		Refused []struct{ Host, Reason string }
	}
	if err := json.Unmarshal(body, &refusal); err != nil || resp.StatusCode != http.StatusBadRequest ||
		refusal.Code != "egress_host_built_in" || len(refusal.Refused) != 1 || refusal.Refused[0].Host != "GitHub.com" {
		t.Errorf("removing a built-in host = %d %s, want 400 naming it", resp.StatusCode, body)
	}
	want("after the refusal", []string{"d.example"}, []string{".b.example"}, all)
	hub.mustJSON("POST", "/api/settings/egress/hosts", map[string]string{"host": "github.com"}, nil)
	hub.mustJSON("POST", remove, map[string]any{"hosts": []string{"github.com"}}, nil)
	want("after an admin's own entry for a built-in host went", []string{"d.example"}, []string{".b.example"}, all)

	hub.wantRefusal("POST", remove, map[string]any{"hosts": []string{"a.example"}, "team": "green"}, 404, "team_not_found")
	if resp, body := hub.do("POST", remove, map[string]any{"hosts": []string{}}); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("a removal with no host = %d %s, want 400", resp.StatusCode, body)
	}
}

// A team holds extra egress hosts of its own, under the hub list's rules:
// added and removed through the egress routes with the team named, shown
// per team in the hub's order of its teams, carried through a rename, and
// refused for a team the hub doesn't have (#1737).
func TestATeamHoldsItsOwnEgressHosts(t *testing.T) {
	t.Parallel()
	hub := startServerArgs(t, t.TempDir(), "--runtime", "bare", "--egress-image", "")
	hub.mustJSON("POST", "/api/teams", map[string]any{"name": "red"}, nil)
	hub.mustJSON("POST", "/api/teams", map[string]any{"name": "blue"}, nil)

	type teamHosts struct {
		Team  string   `json:"team"`
		Extra []string `json:"extra"`
	}
	var view struct {
		Extra []string    `json:"extra"`
		Teams []teamHosts `json:"teams"`
	}
	hub.mustJSON("GET", "/api/settings/egress", nil, &view)
	if want := []teamHosts{{"red", []string{}}, {"blue", []string{}}}; !reflect.DeepEqual(view.Teams, want) {
		t.Fatalf("teams before any host = %+v, want %+v", view.Teams, want)
	}
	hub.mustJSON("POST", "/api/settings/egress/hosts", map[string]string{"host": "*.Registry.example", "team": "red"}, &view)
	hub.mustJSON("POST", "/api/settings/egress/hosts", map[string]string{"host": "pkg.example.dev", "team": "red"}, &view)
	if want := []teamHosts{{"red", []string{".registry.example", "pkg.example.dev"}}, {"blue", []string{}}}; !reflect.DeepEqual(view.Teams, want) || len(view.Extra) != 0 {
		t.Fatalf("after adding red's hosts = %+v, want them on red's list alone", view)
	}
	for _, refused := range []struct {
		body   map[string]string
		status int
		code   string
	}{
		{map[string]string{"host": "10.0.0.1", "team": "red"}, http.StatusBadRequest, "egress_host_invalid"},
		{map[string]string{"host": "pkg.example.dev", "team": "green"}, http.StatusNotFound, "team_not_found"},
	} {
		resp, body := hub.do("POST", "/api/settings/egress/hosts", refused.body)
		if resp.StatusCode != refused.status || !strings.Contains(string(body), `"`+refused.code+`"`) {
			t.Errorf("adding %v = %d %s, want %d %s", refused.body, resp.StatusCode, body, refused.status, refused.code)
		}
	}

	hub.mustJSON("PATCH", "/api/teams/red", map[string]any{"name": "crimson"}, nil)
	hub.mustJSON("DELETE", "/api/settings/egress/hosts/"+url.PathEscape("pkg.example.dev")+"?team=crimson", nil, &view)
	if want := []teamHosts{{"crimson", []string{".registry.example"}}, {"blue", []string{}}}; !reflect.DeepEqual(view.Teams, want) {
		t.Fatalf("after renaming red and removing a host = %+v, want %+v", view.Teams, want)
	}
}
