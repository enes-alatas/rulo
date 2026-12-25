package egress

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// AskTool is the tool a loop asks for a host with, which the hub serves and
// the proxy's refusal names.
const AskTool = "request_egress_host"

// maxHostName is the longest name DNS carries.
const maxHostName = 253

// RequestEntry is entry as a loop may ask for it, canonical, or why not. A
// request sits beside an Allow button with a name the loop chose, so it is
// held to more than an admin's own entry is (#2043): one exact host, never
// a domain with everything under it, spelled in the characters a host name
// has. A letter of another alphabet can draw the same as a Latin one.
func RequestEntry(entry string) (string, error) {
	for _, char := range strings.TrimSpace(entry) {
		if char >= utf8.RuneSelf {
			return "", refuse(entry, "ask for a host in plain ASCII, an international name in its xn-- form")
		}
	}
	canonical, err := Canonical(entry)
	if err != nil {
		return "", err
	}
	host, _ := cutPort(canonical)
	switch {
	case strings.HasPrefix(host, "."):
		return "", refuse(entry, "ask for one exact host, not a domain with everything under it")
	case len(host) > maxHostName:
		return "", refuse(entry, "a host name has at most %d characters", maxHostName)
	case strings.ContainsFunc(host, notNameChar):
		return "", refuse(entry, "not a host name — it has a character no host name has")
	}
	return canonical, nil
}

func notNameChar(char rune) bool {
	return !strings.ContainsRune("abcdefghijklmnopqrstuvwxyz0123456789-_.", char)
}

// HostAndPorts splits an entry into its host and the ports it permits, in
// order; both are empty for an entry the allowlist can't act on.
func HostAndPorts(entry string) (host string, ports []string) {
	host, permitted, err := parseEntry(entry, false)
	if err != nil {
		return "", nil
	}
	if len(permitted) > 1 {
		return host, DefaultPorts
	}
	for port := range permitted {
		ports = append(ports, port)
	}
	return host, ports
}

// Overlapping is the entries for entry's host that would open a port entry
// would, entry among them: a host without a port and the same host with one
// of DefaultPorts open the same port under two spellings.
func Overlapping(entry string) []string {
	host, ports := HostAndPorts(entry)
	if len(ports) == 1 && !slices.Contains(DefaultPorts, ports[0]) {
		return []string{entry}
	}
	entries := []string{host}
	for _, port := range ports {
		entries = append(entries, host+":"+port)
	}
	return entries
}

// Covers reports whether the allowlist already permits all entry would.
func (allowlist *Allowlist) Covers(entry string) bool {
	host, ports := HostAndPorts(entry)
	for _, port := range ports {
		if !allowlist.Allows(host, port) {
			return false
		}
	}
	return len(ports) > 0
}
