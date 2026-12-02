package guard

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/sandbox"
	"github.com/Autumn-27/norma/hook"
)

type runtimeGateProbe struct{ calls int }

func (g *runtimeGateProbe) CheckTargets(context.Context, intercept.TargetScope, string, []byte) ([]intercept.TargetRequest, intercept.TargetResult) {
	g.calls++
	return nil, intercept.TargetResult{}
}
func (*runtimeGateProbe) RequestTargets(context.Context, intercept.TargetScope, string, []byte, []intercept.TargetRequest, *intercept.Decision) intercept.TargetResult {
	return intercept.TargetResult{}
}
func TestRuntimeGateDelegatesOnlyControlledBash(t *testing.T) {
	g := New()
	gate := &runtimeGateProbe{}
	g.gate = gate
	base := intercept.WithTargetScope(context.Background(), intercept.TargetScope{TaskID: "1", Enabled: func() bool { return true }})
	ctx := sandbox.WithRuntimeObservation(base, filepath.Join(t.TempDir(), "ledger.json"))
	event := hook.Event{ToolName: "Bash", Input: []byte(`{"command":"echo Chrome/131.0.0.0"}`)}
	if r := g.preToolUse(ctx, event); r.Decision == "block" || gate.calls != 0 {
		t.Fatal("controlled Bash still scanned")
	}
	g.preToolUse(base, event)
	if gate.calls != 1 {
		t.Fatal("uncontrolled Bash lost its target gate")
	}
	event.ToolName = "shell_open"
	g.preToolUse(ctx, event)
	if gate.calls != 2 {
		t.Fatal("stateful local shell lost its target gate")
	}
}
func TestRuntimeEvidenceAndG5ArePlatformControlled(t *testing.T) {
	g := New()
	ctx := sandbox.WithRuntimeObservation(context.Background(), filepath.Join(t.TempDir(), "ledger.json"))
	gen, _ := sandbox.BeginObservation(ctx)
	c := &sandbox.ExecutionControl{Code: "TARGET_APPROVAL_PENDING", Targets: []string{"target.test:443"}}
	if err := sandbox.FinishObservation(ctx, gen, sandbox.ExecResponse{Control: c}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"record_fact", "report_finding", "record_coverage", "add_task_hint", "prove_goal"} {
		r := g.preToolUse(ctx, hook.Event{ToolName: name, Input: []byte(`{}`)})
		if r.Decision != "block" || !strings.Contains(r.Message, "RETEST_REQUIRED") {
			t.Fatalf("evidence tool %s passed: %+v", name, r)
		}
	}
	g.postToolUse(ctx, hook.Event{ToolName: "Bash", IsError: true, Result: []byte(c.Message())})
	if a := g.Attributions(); a["platform_control"] != 1 || a["error"] != 0 {
		t.Fatalf("platform block misattributed: %v", a)
	}
}
