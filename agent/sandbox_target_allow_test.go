package agent

import (
	"context"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/internal/domainmatch"
	"github.com/Autumn-27/artex/sandbox"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"testing"
)

func TestSandboxTargetAllowPreservesDomainAtDial(t *testing.T) {
	dsn, _, err := db.DSN()
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	pg, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	task, err := pg.CreateTaskWithOptions("sandbox target allow", "test", db.TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer pg.DeleteTask(task.ID)
	row, err := pg.Assets().CreateTaskInterceptRule(task.ID, "allow", "fuzzy_domain", "*.example.com", "", true)
	if err != nil {
		t.Fatal(err)
	}
	ic := intercept.New(pg)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer srv.Close()
	ic.SetBaseDialer(func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != "203.0.113.7:80" {
			t.Errorf("dial did not retain approved IP: %s", addr)
		}
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	})
	scope := intercept.TargetScope{TaskID: strconv.FormatInt(task.ID, 10), Enabled: func() bool { return true }, Interceptor: ic}
	ctx := intercept.WithTargetScope(context.Background(), scope)
	p, _ := sandbox.NewEgressPolicy(scope.TaskID, nil, nil, nil)
	p.DomainRules = []domainmatch.Rule{{Kind: "fuzzy_domain", Pattern: "*.example.com"}}
	p.Resolver = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("203.0.113.7")}, nil
	}
	dial := SandboxScopeDialContext("WebFetch", p, intercept.PinnedDialer("WebFetch", true))
	conn, err := dial(ctx, "tcp", "app.example.com:80")
	if err != nil {
		t.Fatalf("domain allow became an IP approval: %v", err)
	}
	conn.Close()
	var pending int
	if err := pg.QueryRow(`SELECT count(*) FROM intercept_pending WHERE task_id=$1 AND status='pending'`, scope.TaskID).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("unexpected pending approvals %d: %v", pending, err)
	}
	_, err = pg.Assets().CreateTaskInterceptRule(task.ID, "block", "exact_ip", "203.0.113.7", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if conn, err := dial(ctx, "tcp", "app.example.com:80"); err == nil {
		conn.Close()
		t.Fatal("resolved IP block bypassed")
	}
	if err := pg.Assets().ToggleTaskInterceptRule(task.ID, row.ID, false); err != nil {
		t.Fatal(err)
	}
}
