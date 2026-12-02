package server

import (
	"context"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"net/netip"
	"strconv"
	"testing"
)

func TestTaskAllowRulesReachSandboxWithoutBroadening(t *testing.T) {
	dsn, _, err := db.DSN()
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	pg, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	task, err := pg.CreateTaskWithOptions("task allow egress", "test", db.TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer pg.DeleteTask(task.ID)
	var wildcardID int64
	for _, rule := range []struct {
		kind, pattern string
		enabled       bool
	}{
		{"fuzzy_domain", "*.example.com", true}, {"exact_domain", "only.example.org", true}, {"exact_ip", "203.0.113.7", true}, {"fuzzy_domain", "*.disabled.test", false},
	} {
		row, err := pg.Assets().CreateTaskInterceptRule(task.ID, "allow", rule.kind, rule.pattern, "", rule.enabled)
		if err != nil {
			t.Fatal(err)
		}
		if rule.pattern == "*.example.com" {
			wildcardID = row.ID
		}
	}
	policy := func() *agent.SandboxRunInfo {
		info := taskSandboxRunInfo(pg, t.TempDir(), strconv.FormatInt(task.ID, 10))
		return &info
	}
	check := func(info *agent.SandboxRunInfo, host string, want bool) {
		t.Helper()
		ctx := agent.WithSandboxRunInfo(context.Background(), *info)
		p := agent.SandboxEgressPolicy(ctx)
		p.Resolver = func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("203.0.113.8")}, nil
		}
		_, err := p.ResolveAndCheck(ctx, host)
		if (err == nil) != want {
			t.Fatalf("host=%s allowed=%v want=%v error=%v", host, err == nil, want, err)
		}
	}
	info := policy()
	for _, host := range []string{"app.example.com", "only.example.org", "203.0.113.7"} {
		check(info, host, true)
	}
	for _, host := range []string{"example.com", "sub.only.example.org", "x.disabled.test", "203.0.113.8"} {
		check(info, host, false)
	}
	if err := pg.Assets().ToggleTaskInterceptRule(task.ID, wildcardID, false); err != nil {
		t.Fatal(err)
	}
	check(policy(), "app.example.com", false)
}
