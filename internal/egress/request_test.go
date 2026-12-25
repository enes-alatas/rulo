package egress

import (
	"slices"
	"strings"
	"testing"
)

// A loop may ask for one exact host, with a port or without, and is told
// why it may not ask for anything else (#2043).
func TestALoopAsksForOneExactASCIIHost(t *testing.T) {
	for entry, want := range map[string]string{
		"PKG.Example.dev.":     "pkg.example.dev",
		"db.example.com:05432": "db.example.com:5432",
		"my_db.example.com":    "my_db.example.com",
		"xn--gthub-n4a.com":    "xn--gthub-n4a.com",
	} {
		if got, err := RequestEntry(entry); err != nil || got != want {
			t.Errorf("RequestEntry(%q) = %q, %v; want %q", entry, got, err, want)
		}
	}
	for entry, why := range map[string]string{
		".example.com":                    "one exact host",
		"*.example.com":                   "one exact host",
		"g\u0456thub.com":                 "plain ASCII",
		"10.0.0.1":                        "IP literal",
		"https://example.com/x":           "not a URL",
		"exa%6dple.com":                   "a character no host name has",
		"a|b.example.com":                 "a character no host name has",
		"":                                "no host",
		strings.Repeat("a.", 126) + "com": "at most 253",
	} {
		if got, err := RequestEntry(entry); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("RequestEntry(%q) = %q, %v; want it refused with %q", entry, got, err, why)
		}
	}
}

// Two spellings of one port are one host to a rejection: with no port, and
// with a port an entry without one opens (#2043).
func TestOverlappingNamesEverySpellingOfAPort(t *testing.T) {
	for entry, want := range map[string][]string{
		"pkg.example.dev":      {"pkg.example.dev", "pkg.example.dev:80", "pkg.example.dev:443"},
		"pkg.example.dev:443":  {"pkg.example.dev", "pkg.example.dev:443"},
		"pkg.example.dev:8443": {"pkg.example.dev:8443"},
	} {
		if got := Overlapping(entry); !slices.Equal(got, want) {
			t.Errorf("Overlapping(%q) = %q, want %q", entry, got, want)
		}
	}
}

// Covers judges an entry as the proxy would its requests: a domain entry
// covers a host under it, and an entry without a port needs both of the
// ports it would open.
func TestCoversJudgesEveryPortAnEntryOpens(t *testing.T) {
	allowlist := New([]string{".example.com", "one.example.dev:443", "db.example.dev:5432"})
	for entry, want := range map[string]bool{
		"api.example.com":       true,
		"api.example.com:443":   true,
		"api.example.com:22":    false,
		"one.example.dev:443":   true,
		"one.example.dev":       false,
		"db.example.dev:5432":   true,
		"db.example.dev":        false,
		"other.example.dev":     false,
		"https://example.com/x": false,
	} {
		if got := allowlist.Covers(entry); got != want {
			t.Errorf("Covers(%q) = %t, want %t", entry, got, want)
		}
	}
	if host, ports := HostAndPorts("db.example.dev:5432"); host != "db.example.dev" || !slices.Equal(ports, []string{"5432"}) {
		t.Errorf("HostAndPorts of a host with a port = %q %v", host, ports)
	}
	if host, ports := HostAndPorts("example.com"); host != "example.com" || !slices.Equal(ports, []string{"80", "443"}) {
		t.Errorf("HostAndPorts of a host without one = %q %v", host, ports)
	}
}
