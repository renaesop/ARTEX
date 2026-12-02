package sandbox

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRuntimeApprovalRejectsImmediatelyAndDoesNotReplay(t *testing.T) {
	var approved atomic.Bool
	var checks, dials, sideEffects atomic.Int32
	decisions := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req ConnectionRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Host != "app.example.test" || req.IP != "203.0.113.7" {
			t.Error("incorrect actual connection destination")
		}
		checks.Add(1)
		d := ConnectionDecision{Allowed: approved.Load()}
		if !d.Allowed {
			d.Code = "TARGET_APPROVAL_PENDING"
			d.PendingID = 42
		}
		_ = json.NewEncoder(w).Encode(d)
	}))
	defer decisions.Close()
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), "http://127.0.0.1/") || !strings.Contains(r.UserAgent(), "131.0.0.0") {
			t.Error("payload changed")
		}
		_, _ = io.WriteString(w, "fresh observation")
	}))
	defer upstream.Close()
	journal := filepath.Join(t.TempDir(), "runtime.jsonl")
	auth, err := NewRuntimeAuthorizer(decisions.URL, "task-secret", "7", journal)
	if err != nil {
		t.Fatal(err)
	}
	defer auth.Close()
	if err := auth.Ready(); err != nil {
		t.Fatal(err)
	}
	policy, _ := NewEgressPolicy("7", nil, nil, nil)
	policy.Runtime = auth
	policy.Resolver = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("203.0.113.7")}, nil
	}
	policy.Dialer = func(ctx context.Context, network, addr string) (net.Conn, error) {
		dials.Add(1)
		if addr != "203.0.113.7:443" {
			t.Errorf("wrong dial: %s", addr)
		}
		return (&net.Dialer{}).DialContext(ctx, network, upstream.Listener.Addr().String())
	}
	proxy := httptest.NewServer(NewEgressProxy(policy))
	defer proxy.Close()
	pu, _ := url.Parse(proxy.URL)
	tr := &http.Transport{Proxy: http.ProxyURL(pu), TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 2 * time.Second}
	run := func(ctx context.Context) (ExecResponse, error) {
		sideEffects.Add(1)
		req, _ := http.NewRequestWithContext(ctx, "POST", "https://app.example.test/", strings.NewReader(`{"model":"$(curl http://127.0.0.1/)"}`))
		req.Header.Set("User-Agent", "Chrome/131.0.0.0")
		res, err := client.Do(req)
		if err == nil {
			io.Copy(io.Discard, res.Body)
			res.Body.Close()
		}
		// Deliberately swallow the failure, like Python try/except or `curl || true`.
		return ExecResponse{ExitCode: 0, Stdout: "target is slow", Stderr: "timeout", DurationMS: 999999}, nil
	}
	start := time.Now()
	blocked, err := observeRuntime(context.Background(), journal, run)
	if err != nil || blocked.Control == nil || blocked.Control.Code != "TARGET_APPROVAL_PENDING" {
		t.Fatalf("lost control: %+v %v", blocked, err)
	}
	if time.Since(start) > time.Second || blocked.Stdout != "" || blocked.DurationMS != 0 || blocked.TimedOut || dials.Load() != 0 {
		t.Fatalf("human wait or invalid observation leaked: %+v", blocked)
	}
	approved.Store(true)
	if sideEffects.Load() != 1 || checks.Load() != 1 || dials.Load() != 0 {
		t.Fatal("approval replayed execution")
	}
	fresh, err := observeRuntime(context.Background(), journal, run)
	if err != nil || fresh.Control != nil || len(fresh.ObservedTargets) != 1 || fresh.ObservedTargets[0] != "app.example.test:443" || dials.Load() != 1 {
		t.Fatalf("fresh test failed: %+v %v", fresh, err)
	}
	if sideEffects.Load() != 2 {
		t.Fatal("unexpected replay")
	}
}

func TestRuntimeApprovalServiceFailureIsPlatformControl(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer srv.Close()
	journal := filepath.Join(t.TempDir(), "runtime.jsonl")
	a, err := NewRuntimeAuthorizer(srv.URL, "secret", "1", journal)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := a.Ready(); err != nil {
		t.Fatal(err)
	}
	p, _ := NewEgressPolicy("1", nil, nil, nil)
	p.Runtime = a
	var dialed bool
	p.Dialer = func(context.Context, string, string) (net.Conn, error) { dialed = true; return nil, nil }
	res, err := observeRuntime(context.Background(), journal, func(ctx context.Context) (ExecResponse, error) {
		_, _, _ = p.DialPinned(ctx, "203.0.113.7", 443, "https-connect")
		return ExecResponse{ExitCode: 0, Stdout: "unavailable"}, nil
	})
	if err != nil || res.Control == nil || res.Control.Code != "TARGET_GATE_UNAVAILABLE" || dialed || res.Stdout != "" {
		t.Fatalf("unsafe failure %+v %v", res, err)
	}
}

func TestRuntimeJournalRejectsIncompleteControlAndOldProxy(t *testing.T) {
	journal := filepath.Join(t.TempDir(), "runtime.jsonl")
	a, err := NewRuntimeAuthorizer("http://invalid", "secret", "1", journal)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := a.Ready(); err != nil {
		t.Fatal(err)
	}
	res, err := observeRuntime(context.Background(), journal, func(ctx context.Context) (ExecResponse, error) {
		_ = a.write(runtimeEvent{Kind: "begin", ID: 1, Target: "a.test:443"})
		return ExecResponse{ExitCode: 0, Stdout: "success"}, nil
	})
	if err != nil || res.Control == nil || res.Stdout != "" {
		t.Fatalf("incomplete RPC trusted %+v %v", res, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ran := false
	res, err = observeRuntime(ctx, filepath.Join(t.TempDir(), "missing"), func(context.Context) (ExecResponse, error) { ran = true; return ExecResponse{}, nil })
	if err != nil || ran || res.Control == nil {
		t.Fatal("old proxy executed command")
	}
}

func TestObservationBarrierPersistsAndRequiresFreshRetest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.json")
	ctx := WithRuntimeObservation(context.Background(), path)
	generation, err := BeginObservation(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = FinishObservation(ctx, generation, controlledResponse(&ExecutionControl{Code: "TARGET_APPROVAL_PENDING", Targets: []string{"a.test:443"}})); err != nil {
		t.Fatal(err)
	}
	ctx = WithRuntimeObservation(context.Background(), path) // new run / restarted panel
	if ObservationEvidenceError(ctx, "record_fact") == nil {
		t.Fatal("barrier did not persist")
	}
	_ = FinishObservation(ctx, generation, ExecResponse{ObservedTargets: []string{"a.test:443"}})
	if ObservationEvidenceError(ctx, "report_finding") == nil {
		t.Fatal("older parallel run cleared barrier")
	}
	generation, _ = BeginObservation(ctx)
	for _, res := range []ExecResponse{{ExitCode: 0}, {ExitCode: 1, ObservedTargets: []string{"a.test:443"}}, {ObservedTargets: []string{"other.test:443"}}} {
		_ = FinishObservation(ctx, generation, res)
		if ObservationEvidenceError(ctx, "record_coverage") == nil {
			t.Fatal("approval/no-op/failure/unrelated destination cleared barrier")
		}
	}
	_ = FinishObservation(ctx, generation, ExecResponse{ObservedTargets: []string{"a.test:443"}})
	if err = ObservationEvidenceError(ctx, "record_fact"); err != nil {
		t.Fatal(err)
	}
	if TaskApprovalToken("master", "1") == TaskApprovalToken("master", "2") {
		t.Fatal("task auth not scoped")
	}
}
