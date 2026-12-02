package sandbox

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/internal/domainmatch"
)

func TestDomainRulesPreserveScopeAndAddressRestrictions(t *testing.T) {
	p, _ := NewEgressPolicy("task", nil, nil, nil)
	p.DomainRules = []domainmatch.Rule{{Kind: "fuzzy_domain", Pattern: "*.example.com"}, {Kind: "exact_domain", Pattern: "only.example.org"}}
	answer := "203.0.113.7"
	p.Resolver = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr(answer)}, nil
	}
	for _, host := range []string{"app.example.com", "a.b.example.com", "only.example.org"} {
		if _, err := p.ResolveAndCheck(context.Background(), host); err != nil {
			t.Fatal(err)
		}
	}
	for _, host := range []string{"example.com", "app.example.com.evil.test", "sub.only.example.org", "203.0.113.7"} {
		if _, err := p.ResolveAndCheck(context.Background(), host); err == nil {
			t.Fatalf("unexpected allow %s", host)
		}
	}
	for _, ip := range []string{"127.0.0.1", "10.0.0.1", "169.254.169.254", "::1"} {
		answer = ip
		if _, err := p.ResolveAndCheck(context.Background(), "app.example.com"); err == nil {
			t.Fatalf("wildcard allowed reserved IP %s", ip)
		}
	}
}

func TestDomainRulesReachProxyAndRevoke(t *testing.T) {
	var envs [][]string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/containers/create" {
			var spec struct{ Env []string }
			if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
				t.Error(err)
			}
			if strings.Contains(r.URL.Query().Get("name"), "egress") {
				envs = append(envs, spec.Env)
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"Id": r.URL.Query().Get("name")})
			return
		}
		if r.URL.Path == "/networks/create" {
			_ = json.NewEncoder(w).Encode(map[string]string{"Id": "test-net"})
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	root := t.TempDir()
	sock := filepath.Join(root, "docker.sock")
	listener, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close(); _ = listener.Close() })
	b := NewDockerBackend(DockerConfig{SocketPath: sock, WorkspaceRoot: filepath.Join(root, "work"), AuditRoot: filepath.Join(root, "audit")})
	rule := domainmatch.Rule{Kind: "fuzzy_domain", Pattern: "*.example.com"}
	for _, rules := range [][]domainmatch.Rule{{rule}, {rule}, nil} {
		if _, err := b.ensureTask(context.Background(), "allow", nil, nil, rules...); err != nil {
			t.Fatal(err)
		}
	}
	if len(envs) != 2 {
		t.Fatalf("expected create + revoke, not same-scope recreation: %v", envs)
	}
	for n, env := range envs {
		found := false
		for _, entry := range env {
			if raw, ok := strings.CutPrefix(entry, "ARTEX_SCOPE_DOMAIN_RULES="); ok {
				found = true
				var got []domainmatch.Rule
				if err := json.Unmarshal([]byte(raw), &got); err != nil {
					t.Fatal(err)
				}
				if n == 0 && (len(got) != 1 || got[0] != rule) {
					t.Fatalf("lost typed rules: %v", got)
				}
				if n == 1 && len(got) != 0 {
					t.Fatalf("revoked rule retained: %v", got)
				}
			}
		}
		if !found {
			t.Fatal("missing domain rules env")
		}
	}
}
