package domainmatch

import "testing"

func TestRuleMatch(t *testing.T) {
	tests := []struct {
		kind, pattern, host string
		want                bool
	}{
		{"fuzzy_domain", "*.shein.*", "us.shein.com", true},
		{"fuzzy_domain", "*.shein.*", "m.shein.co.uk", true},
		{"fuzzy_domain", "*.SHEIN.*.", "US.SHEIN.COM.", true},
		{"fuzzy_domain", "*.shein.*", "shein.com", false},
		{"fuzzy_domain", "*.shein.*", "us.notshein.com", false},
		{"fuzzy_domain", "*.example.com", "a.b.example.com", true},
		{"fuzzy_domain", "*.example.com", "a.example.com.evil.test", false},
		{"fuzzy_domain", "api*.example.com", "api-v1.example.com", true},
		{"fuzzy_domain", "*bücher.example", "xn--bcher-kva.example", false},
		{"fuzzy_domain", "*.bücher.example", "a.xn--bcher-kva.example", true},
		{"fuzzy_domain", ".shein.", "us.shein.com", true},
		{"fuzzy_domain", "shein", "notshein.example", true},
		{"fuzzy_domain", "*", "example.com", true},
		{"fuzzy_domain", "", "example.com", false},
		{"fuzzy_domain", "*", "", false},
		{"exact_domain", "EXAMPLE.COM.", "example.com", true},
		{"exact_domain", "example.com", "sub.example.com", false},
		{"exact_domain", "*.example.com", "sub.example.com", false},
		{"domain_suffix", "*.example.com", "example.com", true},
		{"domain_suffix", "example.com", "sub.example.com", true},
		{"domain_suffix", "example.com", "badexample.com", false},
		{"domain_suffix", "example.com", "example.com.evil.test", false},
	}
	for _, tt := range tests {
		t.Run(tt.kind+"/"+tt.pattern+"/"+tt.host, func(t *testing.T) {
			if got := (Rule{Kind: tt.kind, Pattern: tt.pattern}).Match(tt.host); got != tt.want {
				t.Fatalf("got %v want %v", got, tt.want)
			}
		})
	}
}
