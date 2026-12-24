// Package egress holds the host allowlist a workstation's outbound traffic is
// measured against (ADR-0028). It is shared: the hub decides which hosts a
// workstation may reach, and the proxy binary that enforces it (cmd/rulo-egress)
// links the same list, so there is exactly one definition of the default.
package egress

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// HostGroup is a run of built-in hosts and the one reason they are there,
// which the settings API serves beside them.
type HostGroup struct {
	Reason string   `json:"reason"`
	Hosts  []string `json:"hosts"`
}

// BuiltIn is what a loop needs to do its job, and nothing else. Every entry
// earns its place; adding one is a PR with a reason, and the reason is data
// because the operator is shown it beside the hosts (#542).
//
// A leading dot means "this domain and anything under it"; everything else is
// an exact host. Names only — matching happens before the name is resolved
// (ADR-0028), so an address is never what is compared.
var BuiltIn = []HostGroup{
	{
		Reason: "Claude: the API the loop's own turns run against, plus the hosts the CLI needs to authenticate (the hub's own sign-in included) and to check its version.",
		Hosts:  []string{"api.anthropic.com", "statsig.anthropic.com", "console.anthropic.com", "platform.claude.com", "downloads.claude.ai"},
	},
	{
		Reason: "GitHub: the work itself, through gh, git over HTTPS, and release and archive downloads.",
		Hosts:  []string{"github.com", "api.github.com", "codeload.github.com", ".githubusercontent.com", "cli.github.com"},
	},
	{
		Reason: "Go: the module proxy and checksum database a loop installs Go modules through.",
		Hosts:  []string{"proxy.golang.org", "sum.golang.org"},
	},
	{
		Reason: "npm: the registry a loop installs JavaScript packages from.",
		Hosts:  []string{"registry.npmjs.org"},
	},
	{
		Reason: "Python: pip resolves a package on pypi.org's index and downloads it from files.pythonhosted.org; either alone fails the install.",
		Hosts:  []string{"pypi.org", "files.pythonhosted.org"},
	},
	{
		Reason: "Debian: the archives the workstation image's own package manager installs from.",
		Hosts:  []string{"deb.debian.org", "security.debian.org"},
	},
}

// DefaultHosts is every built-in host, in BuiltIn's order, on a fresh slice
// the caller may append to.
func DefaultHosts() []string {
	var hosts []string
	for _, group := range BuiltIn {
		hosts = append(hosts, group.Hosts...)
	}
	return hosts
}

// Canonical is entry as the allowlist reads it: trimmed, lowercased, a
// leading *. read as the domain form's dot, the trailing dot dropped and the
// port in decimal. Two entries with one canonical form permit the same
// thing, so a stored list keys on it.
func Canonical(entry string) (string, error) {
	host, ports, err := parseEntry(entry, true)
	if err != nil {
		return "", err
	}
	if !HasPort(entry) {
		return host, nil
	}
	for port := range ports { // a port of its own is the only one it permits
		host += ":" + port
	}
	return host, nil
}

// HasPort reports whether entry names a port of its own rather than taking
// DefaultPorts.
func HasPort(entry string) bool {
	_, port := cutPort(strings.TrimSpace(entry))
	return port != ""
}

// GatewayHost is the name the proxy reaches the operator's machine by, and
// so the one a loop's hub traffic is addressed to (ADR-0026).
const GatewayHost = "host.docker.internal"

// OpensGateway reports whether entry would open GatewayHost, by that name
// or by a domain holding it, on a port of its own or on DefaultPorts: the
// operator's machine, where the hub's API and what serves it are (#238).
func OpensGateway(entry string) bool {
	_, ports, err := parseEntry(entry, false)
	if err != nil {
		return false
	}
	allowlist := New([]string{entry})
	for port := range ports {
		if allowlist.Allows(GatewayHost, port) {
			return true
		}
	}
	return false
}

// DefaultPorts are the ports an entry without one of its own permits: the two
// the web is served on. An allowlisted host is not a blanket tunnel to every
// port it listens on — the gateway entry in particular names the hub's port
// and nothing else, so a loop cannot CONNECT to ssh or a database on the
// operator's own machine (ADR-0028).
var DefaultPorts = []string{"80", "443"}

// Allowlist decides whether a host may be reached, and on which port.
type Allowlist struct {
	exact   map[string]map[string]bool // host -> permitted ports
	domains []domainRule
}

type domainRule struct {
	suffix string // with its leading dot
	ports  map[string]bool
}

// New builds an allowlist from entries. An entry is a host, optionally with
// one port of its own ("host.docker.internal:8081", the hub's loop-facing
// listener — never its API port, #238); without a port it
// permits DefaultPorts. Entries are normalized (lowercase, trailing dot
// dropped), and anything Validate rejects — an empty entry from a stray
// comma, a pasted URL, a scheme where a port belongs — is left out.
func New(entries []string) *Allowlist {
	allowlist := &Allowlist{exact: map[string]map[string]bool{}}
	for _, entry := range entries {
		// An entry that cannot be acted on is left out rather than kept as a
		// rule matching nothing: whoever accepted it reports it (Validate),
		// and the allowlist itself holds only rules that can fire.
		host, ports, err := parseEntry(entry, false)
		if err != nil {
			continue
		}
		switch {
		case host == "" || host == ".":
		case strings.HasPrefix(host, "."):
			allowlist.domains = append(allowlist.domains, domainRule{suffix: host, ports: ports})
		default:
			if allowlist.exact[host] == nil {
				allowlist.exact[host] = map[string]bool{}
			}
			for port := range ports {
				allowlist.exact[host][port] = true
			}
		}
	}
	sort.Slice(allowlist.domains, func(i, j int) bool { return allowlist.domains[i].suffix < allowlist.domains[j].suffix })
	return allowlist
}

// Allows reports whether host may be reached on port. Both are the values the
// client asked for, already split apart by the caller — Allows does no parsing
// of its own, so handing it "example.com:443" as the host refuses.
func (allowlist *Allowlist) Allows(host, port string) bool {
	host = normalize(host)
	if host == "" || port == "" {
		return false
	}
	if ports, ok := allowlist.exact[host]; ok && ports[port] {
		return true
	}
	for _, domain := range allowlist.domains {
		// ".example.com" covers "api.example.com" and "example.com" itself,
		// which is what an operator writing the dotted form means.
		if strings.HasSuffix(host, domain.suffix) || host == domain.suffix[1:] {
			if domain.ports[port] {
				return true
			}
		}
	}
	return false
}

// Entries returns what this allowlist permits, sorted, host:port per line —
// for logging what a proxy is enforcing.
func (allowlist *Allowlist) Entries() []string {
	var entries []string
	for host, ports := range allowlist.exact {
		entries = append(entries, render(host, ports)...)
	}
	for _, domain := range allowlist.domains {
		entries = append(entries, render(domain.suffix, domain.ports)...)
	}
	sort.Strings(entries)
	return entries
}

func render(host string, ports map[string]bool) []string {
	rendered := make([]string, 0, len(ports))
	for port := range ports {
		rendered = append(rendered, host+":"+port)
	}
	return rendered
}

// Validate reports what is wrong with an entry, or nil when it is one this
// allowlist can act on. An unusable entry permits nothing — it fails closed,
// which is safe but silent — so whoever accepts entries from an operator
// (`--egress-allow`, `--allow`) says so at startup rather than leaving a host
// mysteriously unreachable.
func Validate(entry string) error {
	_, _, err := parseEntry(entry, false)
	return err
}

// EntryError is why an entry can't be allowlisted. Reason stands without the
// entry in it, for a caller that shows the entry itself (#2028).
type EntryError struct {
	Entry  string
	Reason string
}

func (refusal *EntryError) Error() string {
	return fmt.Sprintf("%q: %s", refusal.Entry, refusal.Reason)
}

func refuse(entry, reason string, args ...any) error {
	return &EntryError{Entry: entry, Reason: fmt.Sprintf(reason, args...)}
}

// parseEntry reads one entry into the host and the ports it permits. It is
// the single definition of what an entry means: New keeps what it accepts,
// Validate reports what it rejects, and neither can drift from the other.
//
// The ports come back in the spelling a client will ask with — decimal, no
// sign, no leading zeros — because matching is on the string. "example.com:0443"
// is an ordinary typo with an unambiguous intent, so it becomes 443 rather
// than an entry that is live in the list and dead in practice.
//
// incoming is true only for an entry on its way into a stored list
// (Canonical): only there is a leading *. read as the domain form.
func parseEntry(entry string, incoming bool) (host string, ports map[string]bool, err error) {
	if strings.Contains(entry, "/") {
		// Before the port is cut: a URL's scheme ends in a colon, so the rest
		// of it would be refused as a port, which says nothing of the URL.
		return "", nil, refuse(entry, "a host, not a URL — drop the scheme and path")
	}
	rawHost, rawPort := cutPort(strings.TrimSpace(entry))
	if incoming {
		rawHost = domainForm(rawHost)
	}
	if err := validHost(entry, rawHost); err != nil {
		return "", nil, err
	}
	permitted := map[string]bool{}
	if rawPort == "" {
		for _, port := range DefaultPorts {
			permitted[port] = true
		}
		return normalize(rawHost), permitted, nil
	}
	number, err := strconv.Atoi(rawPort)
	if err != nil {
		return "", nil, refuse(entry, "%q is not a port number — the allowlist names ports, not schemes", rawPort)
	}
	if number < 1 || number > 65535 {
		return "", nil, refuse(entry, "port %d is outside 1-65535", number)
	}
	permitted[strconv.Itoa(number)] = true
	return normalize(rawHost), permitted, nil
}

// domainForm reads a leading "*." as the leading dot it means: operators
// write *.example.com for a domain and everything under it, which is what
// .example.com allows (#972). It reads an entry on its way in, so only the
// dotted form is stored. An entry stored with a * before then stays one New
// leaves out, permitting nothing, as it did: reading it now would open a
// domain at the wall that the operator never saw opened.
func domainForm(host string) string {
	if rest, ok := strings.CutPrefix(strings.TrimSpace(host), "*."); ok {
		return "." + rest
	}
	return host
}

// validHost holds an entry's host to what a client can actually ask for: a
// name. A leading dot (the domain form) is the only punctuation with meaning
// here, and a trailing one is normalized away.
func validHost(entry, host string) error {
	switch {
	case strings.TrimSpace(host) == "":
		return refuse(entry, "no host")
	case strings.ContainsAny(host, ":[]"):
		// cutPort split at the last colon, so a colon still here means an
		// IPv6 literal. The allowlist is names only: matching happens before
		// resolution, so an address has nothing to match (ADR-0028).
		return refuse(entry, "host names only — an IP literal cannot be allowlisted")
	case strings.Contains(host, "*"):
		// A wildcard would match nothing at the wall but everything a cloud
		// environment reads it as (ADR-0056); the domain form says it here.
		return refuse(entry, "no wildcards — write .example.com for a domain and everything under it")
	case strings.ContainsAny(host, " \t\r\n@?#`\"'<>(),;"):
		// The quotes, brackets and separators a paste brings along: kept, they
		// make an entry no request can match.
		return refuse(entry, "not a host name")
	case strings.Trim(host, ".") != "" && !strings.ContainsFunc(host, letterOrDigit):
		// A pasted list's bullet, a lone hyphen or its like, which the page
		// sends as an entry of its own (#2032). The whole host is judged, not
		// each label, so an odd name a client could ask for still stands. A
		// host of dots alone is left to the checks below, which say more.
		return refuse(entry, "not a host name — it has no letter or digit")
	}
	labels := strings.Split(strings.Trim(normalize(host), "."), ".")
	if strings.HasPrefix(strings.TrimSpace(host), ".") && len(labels) < 2 {
		// A domain form of one label opens a whole top-level domain at the
		// wall and in every cloud environment, which an operator never means:
		// they dropped the name. Two labels is the floor; .co.uk still passes,
		// since telling a public suffix apart takes a list we don't carry (#981).
		return refuse(entry, "name the domain, not a top-level one — write .example.com")
	}
	for _, label := range labels {
		if label == "" {
			return refuse(entry, "not a host name")
		}
	}
	if numericLabel(labels[len(labels)-1]) {
		// A name ending in a number is an IPv4 address to a URL parser and
		// to inet_aton, in any of their spellings: 10.0.0.1, 127.1,
		// 2130706433, 0x7f000001. No top-level domain is one (#901).
		return refuse(entry, "host names only — an IP literal cannot be allowlisted")
	}
	return nil
}

func letterOrDigit(char rune) bool {
	return unicode.IsLetter(char) || unicode.IsDigit(char)
}

// numericLabel reports whether label is a number as an IPv4 parser reads
// one: decimal (octal with a leading 0), or hexadecimal after 0x.
func numericLabel(label string) bool {
	digits := "0123456789"
	if hex, ok := strings.CutPrefix(label, "0x"); ok {
		label, digits = hex, "0123456789abcdef"
	}
	return strings.Trim(label, digits) == ""
}

// cutPort splits an entry at its last colon. Both halves come back raw: what
// counts as a port is parseEntry's judgement, and its complaint needs the text
// the operator actually wrote.
func cutPort(entry string) (host, port string) {
	colon := strings.LastIndex(entry, ":")
	if colon < 0 {
		return entry, ""
	}
	return entry[:colon], strings.TrimSpace(entry[colon+1:])
}

func normalize(host string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
}
