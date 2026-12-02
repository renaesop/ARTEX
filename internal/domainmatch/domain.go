// Package domainmatch shares domain rule semantics between asset interception
// and sandbox egress. It has no database or runner dependencies.
package domainmatch

import (
	"golang.org/x/net/idna"
	"strings"
)

type Rule struct {
	Kind    string `json:"kind"`
	Pattern string `json:"pattern"`
}

func Canonical(s string) string {
	d := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), ".")
	if ascii, err := idna.Lookup.ToASCII(d); err == nil && ascii != "" {
		return ascii
	}
	return d
}

func Suffix(s string) string {
	d := strings.TrimSpace(s)
	if rest, ok := strings.CutPrefix(d, "*."); ok {
		d = rest
	} else {
		d = strings.TrimPrefix(d, ".")
	}
	return Canonical(d)
}

func (r Rule) Match(host string) bool {
	host = Canonical(host)
	pattern := Canonical(r.Pattern)
	if host == "" || pattern == "" {
		return false
	}
	switch r.Kind {
	case "exact_domain":
		return host == pattern
	case "domain_suffix":
		suffix := Suffix(r.Pattern)
		return suffix != "" && (host == suffix || strings.HasSuffix(host, "."+suffix))
	case "fuzzy_domain":
		if !strings.Contains(pattern, "*") {
			return strings.Contains(host, pattern)
		}
		// Canonicalize complete IDNA labels even when another label contains '*'.
		labels := strings.Split(pattern, ".")
		for i, label := range labels {
			if !strings.Contains(label, "*") {
				labels[i] = Canonical(label)
			}
		}
		return glob(strings.Join(labels, "."), host)
	}
	return false
}

// glob is anchored, supports only '*' (zero or more characters, including dots),
// and treats all other characters literally. A leading '*.' requires a subdomain.
func glob(pattern, host string) bool {
	parts := strings.Split(pattern, "*")
	if !strings.HasPrefix(host, parts[0]) {
		return false
	}
	rest := host[len(parts[0]):]
	for _, part := range parts[1 : len(parts)-1] {
		n := strings.Index(rest, part)
		if n < 0 {
			return false
		}
		rest = rest[n+len(part):]
	}
	return strings.HasSuffix(rest, parts[len(parts)-1])
}
