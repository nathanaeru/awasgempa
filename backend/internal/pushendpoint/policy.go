// Package pushendpoint defines the DNS-free Web Push endpoint admission policy.
package pushendpoint

import (
	"net/netip"
	"net/url"
	"strings"
)

const MaxEndpointLen = 2048

// ValidDNSName validates the sender's conservative DNS hostname syntax.
func ValidDNSName(h string) bool {
	if len(h) < 4 || len(h) > 253 || h != strings.ToLower(h) {
		return false
	}
	if _, err := netip.ParseAddr(h); err == nil {
		return false
	}
	labels := strings.Split(h, ".")
	if len(labels) < 2 {
		return false
	}
	for _, l := range labels {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for _, c := range []byte(l) {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	last := labels[len(labels)-1]
	return last[0] < '0' || last[0] > '9'
}

// HostSet validates the complete list before constructing an allowlist.
func HostSet(hosts []string) (map[string]struct{}, bool) {
	if len(hosts) == 0 || len(hosts) > 32 {
		return nil, false
	}
	m := make(map[string]struct{}, len(hosts))
	for _, h := range hosts {
		if !ValidDNSName(h) {
			return nil, false
		}
		m[h] = struct{}{}
	}
	return m, true
}

// Valid requires the sender's exact HTTPS host, port and non-root path policy.
// Network address checks remain the responsibility of the guarded dialer.
func Valid(raw string, hosts map[string]struct{}) bool {
	if raw == "" || len(raw) > MaxEndpointLen || strings.ContainsAny(raw, "#\\") || !strings.HasPrefix(raw, "https://") {
		return false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] <= 0x20 || raw[i] >= 0x7f {
			return false
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.Fragment != "" || u.Host == "" {
		return false
	}
	h := u.Hostname()
	if h != strings.ToLower(h) || (u.Port() != "" && u.Port() != "443") || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if _, ok := hosts[h]; !ok || !ValidDNSName(h) {
		return false
	}
	if strings.Trim(u.EscapedPath(), "/") == "" || u.Path == "" || u.Path == "/" {
		return false
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if seg == "." || seg == ".." {
			return false
		}
	}
	return true
}
