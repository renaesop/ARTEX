package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/sandbox"
)

func TestRuntimeConnectionApprovalAndTaskTrust(t *testing.T) {
	t.Setenv(sandbox.EnvRunnerToken, "test-runtime-master")
	t.Setenv(sandbox.EnvRuntimeApproval, "1")
	g := newGateServer(t)
	on := true
	a := g.newTask(t, db.TaskCreateOptions{TargetGate: &on})
	b := g.newTask(t, db.TaskCreateOptions{TargetGate: &on})
	invoke := func(task, token, host, ip string) (int, sandbox.ConnectionDecision) {
		raw, _ := json.Marshal(sandbox.ConnectionRequest{TaskID: task, Host: host, IP: ip, Port: 443, Protocol: "https-connect"})
		r := httptest.NewRequest(http.MethodPost, sandbox.RuntimeApprovalPath, strings.NewReader(string(raw)))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		g.s.Handler().ServeHTTP(w, r)
		var out sandbox.ConnectionDecision
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	tokenA := sandbox.TaskApprovalToken("test-runtime-master", a.ID)
	tokenB := sandbox.TaskApprovalToken("test-runtime-master", b.ID)
	if status, _ := invoke(b.ID, tokenA, "one.example.test", "203.0.113.7"); status != 401 {
		t.Fatalf("cross-task token accepted: %d", status)
	}
	if status, _ := invoke(a.ID, g.token, "one.example.test", "203.0.113.7"); status != 401 {
		t.Fatalf("operator token accepted by internal route: %d", status)
	}
	start := time.Now()
	status, pending := invoke(a.ID, tokenA, "one.example.test", "203.0.113.7")
	if status != 200 || pending.Code != intercept.TargetApprovalPending || pending.PendingID == 0 || time.Since(start) > 2*time.Second {
		t.Fatalf("not immediate/durable: %d %+v", status, pending)
	}
	_, duplicate := invoke(a.ID, tokenA, "one.example.test", "203.0.113.7")
	if duplicate.PendingID != pending.PendingID {
		t.Fatal("duplicate pending row")
	}
	if err := g.m.interceptor.Decide(pending.PendingID, true, "test-operator", "192.0.2.1"); err != nil {
		t.Fatal(err)
	}
	_, approved := invoke(a.ID, tokenA, "one.example.test", "203.0.113.7")
	if !approved.Allowed {
		t.Fatalf("new connection after approval denied: %+v", approved)
	}
	_, rebind := invoke(a.ID, tokenA, "one.example.test", "203.0.113.8")
	if rebind.Code != intercept.TargetApprovalPending {
		t.Fatalf("DNS rebind accepted: %+v", rebind)
	}
	scope := a.targetScope(0)
	oldMode := g.s.sandboxMode
	g.s.sandboxMode = sandbox.ModeRequired
	t.Setenv(sandbox.EnvRuntimeApproval, "0")
	if code, _ := g.do(t, "PATCH", "/api/tasks/"+a.ID, `{"unrestricted_egress":true}`); code != 409 {
		t.Fatalf("unrestricted setting accepted without controlled runtime: %d", code)
	}
	t.Setenv(sandbox.EnvRuntimeApproval, "1")
	g.s.sandboxMode = oldMode
	if code, out := g.do(t, "PATCH", "/api/tasks/"+a.ID, `{"unrestricted_egress":true}`); code != 200 || out["unrestricted_egress"] != true {
		t.Fatalf("trust patch failed: %d %v", code, out)
	}
	if scope.Enabled() {
		t.Fatal("existing target scope ignored live trust flag")
	}
	id, _ := strconv.ParseInt(a.ID, 10, 64)
	stored, err := g.m.pg.GetTask(id)
	if err != nil || !stored.UnrestrictedEgress {
		t.Fatal("trust not persisted")
	}
	// Even private/metadata addresses are an explicit operator opt-in for this task.
	for _, ip := range []string{"10.0.0.7", "169.254.169.254", "203.0.113.9"} {
		_, allowed := invoke(a.ID, tokenA, ip, ip)
		if !allowed.Allowed {
			t.Fatalf("trusted task restricted: %+v", allowed)
		}
		_, other := invoke(b.ID, tokenB, ip, ip)
		if other.Allowed {
			t.Fatal("trust leaked to another task")
		}
	}
	if code, _ := g.do(t, "PATCH", "/api/tasks/"+a.ID, `{"unrestricted_egress":false}`); code != 200 {
		t.Fatal("disable failed")
	}
	if !scope.Enabled() {
		t.Fatal("original target-gate setting was not restored")
	}
	_, denied := invoke(a.ID, tokenA, "10.0.0.7", "10.0.0.7")
	if denied.Allowed || denied.Code != "EGRESS_POLICY_BLOCKED" {
		t.Fatalf("private address allowed after trust off: %+v", denied)
	}
}
