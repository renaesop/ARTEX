package sandbox

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Opt-in only: isolated throwaway containers and synthetic traffic on a Docker
// bridge. Never uses the panel token, production DB, or a real assessment target.
func TestRuntimeDockerIntegration(t *testing.T) {
	image, bridge := os.Getenv("ARTEX_RUNTIME_TEST_PROXY_IMAGE"), os.Getenv("ARTEX_RUNTIME_TEST_BRIDGE")
	if image == "" || bridge == "" {
		t.Skip("set isolated Docker test image and bridge")
	}
	var approved atomic.Bool
	var hits atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/approve" {
			d := ConnectionDecision{Allowed: approved.Load()}
			if !d.Allowed {
				d.Code = "TARGET_APPROVAL_PENDING"
				d.PendingID = 1
			}
			_ = json.NewEncoder(w).Encode(d)
			return
		}
		hits.Add(1)
		fmt.Fprint(w, "fresh canary observation")
	}))
	ln, err := net.Listen("tcp", net.JoinHostPort(bridge, "0"))
	if err != nil {
		t.Fatal(err)
	}
	srv.Listener = ln
	srv.Start()
	defer srv.Close()
	root := t.TempDir()
	ws, audit := filepath.Join(root, "tasks"), filepath.Join(root, "audit")
	b := NewDockerBackend(DockerConfig{WorkerImage: os.Getenv("ARTEX_RUNTIME_TEST_WORKER_IMAGE"), ProxyImage: image, WorkspaceRoot: ws, HostWorkspaceRoot: ws, AuditRoot: audit, HostAuditRoot: audit, TaskNetPrefix: "artex-runtime-test-", EgressNet: "artex-runtime-test-egress", ControlNet: os.Getenv("ARTEX_RUNTIME_TEST_CONTROL_NET"), ApprovalURL: srv.URL + "/approve", ApprovalSecret: "canary-only-not-a-production-key"})
	id := fmt.Sprintf("runtime-test-%d", time.Now().UnixNano())
	defer b.Delete(context.Background(), id)
	command := fmt.Sprintf("echo started >> /workspace/execution-count; (sleep 2; echo orphan >> /workspace/execution-count) & curl -sS --max-time 1 %s/canary || true; echo FALSE_TARGET_SLOW", srv.URL)
	req := ExecRequest{Argv: []string{"bash", "-c", command}, Workdir: "/workspace", TimeoutMS: 10000, RuntimeApproval: RuntimeApprovalVersion}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	res, err := b.Exec(ctx, id, req)
	if err != nil || res.Control == nil || res.Stdout != "" || res.DurationMS != 0 || hits.Load() != 0 {
		t.Fatalf("unsafe blocked exec: %+v %v hits=%d", res, err, hits.Load())
	}
	approved.Store(true)
	time.Sleep(2200 * time.Millisecond)
	raw, err := os.ReadFile(filepath.Join(ws, id, "execution-count"))
	if err != nil || string(raw) != "started\n" {
		t.Fatalf("script replayed or background survived: %q %v", raw, err)
	}
	if hits.Load() != 0 {
		t.Fatal("approval itself caused a network request")
	}
	req.Argv = []string{"bash", "-c", fmt.Sprintf("curl -fsS --max-time 5 %s/canary", srv.URL)}
	res, err = b.Exec(ctx, id, req)
	if err != nil || res.Control != nil || res.ExitCode != 0 || !strings.Contains(res.Stdout, "fresh canary observation") || len(res.ObservedTargets) != 1 || hits.Load() != 1 {
		t.Fatalf("fresh retest failed: %+v %v hits=%d", res, err, hits.Load())
	}
	// A stopped proxy must recover with a new journal, without replaying a script.
	b.mu.Lock()
	proxyID := b.tasks[id].proxyID
	b.mu.Unlock()
	stopped, err := b.dockerDo(ctx, http.MethodPost, "/containers/"+proxyID+"/stop?t=1", nil)
	if err != nil {
		t.Fatal(err)
	}
	stopped.Body.Close()
	recovered, err := b.Exec(ctx, id, req)
	if err != nil || recovered.Control != nil || recovered.ExitCode != 0 || hits.Load() != 2 {
		t.Fatalf("proxy restart did not recover: %+v %v", recovered, err)
	}

}
