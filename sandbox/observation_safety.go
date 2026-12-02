package sandbox

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

type observationKey struct{}
type trustKey struct{}
type observationContext struct{ path string }
type observationLedger struct {
	Generation uint64          `json:"generation"`
	Blocked    map[string]bool `json:"blocked"`
}

var observationMu sync.Mutex
var observationFaults = map[string]bool{}

// WithRuntimeObservation binds evidence safety to a panel-owned file outside
// the worker workspace. It survives task pause/resume and panel restarts.
func WithRuntimeObservation(ctx context.Context, path string) context.Context {
	return context.WithValue(ctx, observationKey{}, observationContext{path: path})
}
func RuntimeObservationEnabled(ctx context.Context) bool {
	v, _ := ctx.Value(observationKey{}).(observationContext)
	return v.path != ""
}
func WithUnrestrictedEgress(ctx context.Context, enabled func() bool) context.Context {
	return context.WithValue(ctx, trustKey{}, enabled)
}
func UnrestrictedEgress(ctx context.Context) bool {
	f, _ := ctx.Value(trustKey{}).(func() bool)
	return f != nil && f()
}
func readObservation(path string) (observationLedger, error) {
	s := observationLedger{Blocked: map[string]bool{}}
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	err = json.Unmarshal(raw, &s)
	if s.Blocked == nil {
		s.Blocked = map[string]bool{}
	}
	return s, err
}
func writeObservation(path string, s observationLedger) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".observation-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
func BeginObservation(ctx context.Context) (uint64, error) {
	v, _ := ctx.Value(observationKey{}).(observationContext)
	if v.path == "" {
		return 0, nil
	}
	observationMu.Lock()
	defer observationMu.Unlock()
	s, err := readObservation(v.path)
	if err != nil {
		return 0, err
	}
	// Verify persistence before starting a command with possible side effects.
	if err = writeObservation(v.path, s); err != nil {
		return 0, err
	}
	return s.Generation, nil
}
func FinishObservation(ctx context.Context, generation uint64, res ExecResponse) error {
	v, _ := ctx.Value(observationKey{}).(observationContext)
	if v.path == "" {
		return nil
	}
	observationMu.Lock()
	defer observationMu.Unlock()
	s, err := readObservation(v.path)
	if err == nil {
		if res.Control != nil {
			s.Generation++
			if len(res.Control.Targets) == 0 {
				s.Blocked["*"] = true
			}
			for _, target := range res.Control.Targets {
				s.Blocked[target] = true
			}
		} else if generation == s.Generation && res.ExitCode == 0 && !res.TimedOut && len(res.ObservedTargets) > 0 {
			// Approval alone, echo/true, a failed probe, and older concurrent executions
			// cannot clear the barrier. Only a fresh successful network test can.
			for _, target := range res.ObservedTargets {
				delete(s.Blocked, target)
			}
			delete(s.Blocked, "*")
		}
		err = writeObservation(v.path, s)
	}
	observationFaults[v.path] = err != nil
	return err
}
func ObservationEvidenceError(ctx context.Context, tool string) error {
	switch tool {
	case "record_fact", "report_finding", "record_coverage", "prove_goal", "add_hint", "add_task_hint", "update_finding_report", "bind_finding_traffic":
	default:
		return nil
	}
	v, _ := ctx.Value(observationKey{}).(observationContext)
	if v.path == "" {
		return nil
	}
	observationMu.Lock()
	defer observationMu.Unlock()
	s, err := readObservation(v.path)
	if err != nil || observationFaults[v.path] || len(s.Blocked) > 0 {
		return fmt.Errorf("[ARTEX PLATFORM CONTROL: RETEST_REQUIRED] Evidence writes are blocked after an interrupted network execution. The target has not been shown to be slow or unavailable. Approval alone is not evidence. Issue a NEW minimal test of every affected destination after approval, then use only its fresh result. Do not replay the interrupted script")
	}
	return nil
}
