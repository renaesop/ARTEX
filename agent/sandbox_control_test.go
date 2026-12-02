package agent

import (
	"github.com/Autumn-27/artex/sandbox"
	"strings"
	"testing"
)

func TestSandboxControlNeverCapturesInvalidOutput(t *testing.T) {
	res := formatSandboxExecResult(sandbox.ExecResponse{ExitCode: 0, Stdout: "FALSE_TIMING_EVIDENCE", Stderr: "FALSE_TIMEOUT", DurationMS: 999999, TimedOut: true, Control: &sandbox.ExecutionControl{Code: "TARGET_APPROVAL_PENDING", Targets: []string{"example.test:443"}}}, nil)
	text := res.Flatten()
	if !res.IsError || strings.Contains(text, "FALSE_") || strings.Contains(text, "999999") || !strings.Contains(text, "NEW, minimal test") || !strings.Contains(text, "NOT resume or replay") {
		t.Fatalf("invalid observation escaped: %s", text)
	}
}
