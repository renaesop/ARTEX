package intercept

import (
	"context"
	"github.com/Autumn-27/artex/db"
	"net"
	"testing"
	"time"
)

func TestTaskAllowWildcardLifecycle(t *testing.T) {
	d := targetTestDB(t)
	ic, resolver := pgGate(t, d)
	scope := taskScope(t, d, ic, time.Minute)
	ref := scope.dbRef(t)
	rule, err := d.Assets().CreateTaskInterceptRule(ref.TaskID, "allow", "fuzzy_domain", "*.example.com", "wildcard", true)
	if err != nil {
		t.Fatal(err)
	}
	check := func(host string, requests int, code string) {
		t.Helper()
		reqs, out := ic.CheckTargets(context.Background(), scope, "WebFetch", fetchInput("https://"+host+"/"))
		if len(reqs) != requests || out.Code != code {
			t.Fatalf("%s: reqs=%+v out=%+v", host, reqs, out)
		}
	}
	resolver.set("app.example.com", "203.0.113.7")
	check("app.example.com", 0, "")
	// A fresh connection may use a new CDN address without extending/minting a pin.
	resolver.set("app.example.com", "203.0.113.8")
	c := &targetCheck{i: ic, ctx: context.Background(), scope: scope, tool: "WebFetch", fresh: true}
	reqs, out := c.run([]Target{{Host: "app.example.com", Port: 443, Kind: TargetDomain}})
	if len(reqs) != 0 || out.Code != "" || c.checked[0].ips[0] != "203.0.113.8" {
		t.Fatalf("CDN change: %+v %+v", reqs, out)
	}
	pins, err := d.ActiveTargetPins(ref, "app.example.com", 443)
	if err != nil || len(pins) != 0 {
		t.Fatalf("allow must not persist pins: %+v %v", pins, err)
	}
	rows := decidedRows(t, d, scope)
	if len(rows) != 1 || rows[0].Audit.Targets[0].Outcome != "task_allow" {
		t.Fatalf("missing task allow audit: %+v", rows)
	}
	other := taskScope(t, d, ic, time.Minute)
	if reqs, out := ic.CheckTargets(context.Background(), other, "WebFetch", fetchInput("https://app.example.com/")); len(reqs) != 1 || out.Code != "" {
		t.Fatalf("cross-task grant: %+v %+v", reqs, out)
	}
	resolver.set("app.example.com.evil.test", "203.0.113.8")
	check("app.example.com.evil.test", 1, "")
	if err := d.Assets().ToggleTaskInterceptRule(ref.TaskID, rule.ID, false); err != nil {
		t.Fatal(err)
	}
	check("app.example.com", 1, "")
	if err := d.Assets().ToggleTaskInterceptRule(ref.TaskID, rule.ID, true); err != nil {
		t.Fatal(err)
	}
	check("app.example.com", 0, "")
	// Resolved-IP blocks beat a matching domain allow, including on fresh DNS.
	block, err := d.Assets().CreateTaskInterceptRule(ref.TaskID, "block", "exact_ip", "203.0.113.8", "", true)
	if err != nil {
		t.Fatal(err)
	}
	c = &targetCheck{i: ic, ctx: context.Background(), scope: scope, tool: "WebFetch", fresh: true}
	if _, out := c.run([]Target{{Host: "app.example.com", Port: 443, Kind: TargetDomain}}); out.Code != TargetRuleBlocked {
		t.Fatalf("allow overrode IP block: %+v", out)
	}
	if _, err := d.Assets().DeleteTaskInterceptRule(ref.TaskID, block.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Assets().DeleteTaskInterceptRule(ref.TaskID, rule.ID); err != nil {
		t.Fatal(err)
	}
	check("app.example.com", 1, "")
}

func TestTaskAllowDialUsesFreshAddressAndChecksRedirect(t *testing.T) {
	g, rec := dialGate(t)
	g.store.allow = []db.AssetInterceptRule{{ID: 1, Enabled: true, Kind: "fuzzy_domain", Pattern: "*.example.com"}}
	srv, _, port := pinnedServer(t, "allowed")
	for _, ip := range []string{"203.0.113.7", "203.0.113.8"} {
		rec.route(net.JoinHostPort(ip, port), srv.Listener.Addr().String())
	}
	ctx := WithTargetScope(context.Background(), g.scope)
	client := pinnedClient(true)
	for _, ip := range []string{"203.0.113.7", "203.0.113.8"} {
		g.res.set("app.example.com", ip)
		if body, err := get(ctx, client, "http://app.example.com:"+port+"/"); err != nil || body != "allowed" {
			t.Fatalf("dial: %s %v", body, err)
		}
	}
	calls := rec.calls()
	if len(calls) != 2 || calls[0] != net.JoinHostPort("203.0.113.7", port) || calls[1] != net.JoinHostPort("203.0.113.8", port) {
		t.Fatalf("not fresh pinned IPs: %v", calls)
	}
	// The redirect gate uses the same rule, but cannot inherit the origin's grant.
	g.res.set("other.test", "203.0.113.7")
	c := &targetCheck{i: g.ic, ctx: ctx, scope: g.scope, tool: "WebFetch", redirectFrom: "app.example.com:80", fresh: true}
	if reqs, out := c.run([]Target{{Host: "other.test", Port: 80, Kind: TargetDomain}}); len(reqs) != 1 || out.Code != "" {
		t.Fatalf("redirect inherited allow: %+v %+v", reqs, out)
	}
}

func TestTaskAllowDoesNotWidenIPURLOrCIDR(t *testing.T) {
	tests := []struct {
		rule   db.AssetInterceptRule
		target checkedTarget
		want   bool
	}{
		{db.AssetInterceptRule{Kind: "exact_ip", Pattern: "203.0.113.7"}, checkedTarget{Target: Target{Kind: TargetDomain, Host: "unapproved.test"}, ips: []string{"203.0.113.7"}}, false},
		{db.AssetInterceptRule{Kind: "exact_ip", Pattern: "203.0.113.7"}, checkedTarget{Target: Target{Kind: TargetIP, Host: "203.0.113.7"}}, true},
		{db.AssetInterceptRule{Kind: "exact_url", Pattern: "https://app.example.com/safe"}, checkedTarget{Target: Target{Kind: TargetDomain, Host: "app.example.com"}}, false},
		{db.AssetInterceptRule{Kind: "cidr", Pattern: "203.0.113.0/25"}, checkedTarget{Target: Target{Kind: TargetCIDR, Host: "203.0.113.0/24"}}, false},
		{db.AssetInterceptRule{Kind: "cidr", Pattern: "203.0.113.0/24"}, checkedTarget{Target: Target{Kind: TargetCIDR, Host: "203.0.113.0/25"}}, true},
	}
	for _, tt := range tests {
		tt.rule.Enabled = true
		if _, got := taskAllowRule([]db.AssetInterceptRule{tt.rule}, &tt.target); got != tt.want {
			t.Fatalf("%+v %+v got %v", tt.rule, tt.target, got)
		}
	}
}
