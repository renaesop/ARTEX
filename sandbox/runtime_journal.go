package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"time"
)

type runtimeObservation struct {
	control   *ExecutionControl
	pending   map[uint64]string
	connected map[string]bool
	partial   []byte
}

func (o *runtimeObservation) read(f *os.File) error {
	offset, err := f.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if st.Size() < offset {
		return fmt.Errorf("runtime journal was truncated")
	}
	raw, err := io.ReadAll(io.LimitReader(f, 8<<20))
	if err != nil {
		return err
	}
	o.partial = append(o.partial, raw...)
	if len(o.partial) > 8<<20 {
		return fmt.Errorf("runtime journal too large")
	}
	for {
		n := bytes.IndexByte(o.partial, '\n')
		if n < 0 {
			break
		}
		var e runtimeEvent
		if err := json.Unmarshal(o.partial[:n], &e); err != nil {
			return err
		}
		o.partial = o.partial[n+1:]
		switch e.Kind {
		case "begin":
			o.pending[e.ID] = e.Target
		case "accepted":
			delete(o.pending, e.ID)
		case "connected":
			o.connected[e.Target] = true
		case "blocked":
			delete(o.pending, e.ID)
			if e.Control == nil || e.Control.Code == "" {
				return fmt.Errorf("invalid control receipt")
			}
			if o.control == nil {
				o.control = e.Control
			} else {
				o.control.Targets = append(o.control.Targets, e.Target)
			}
		default:
			return fmt.Errorf("unexpected runtime journal event")
		}
	}
	return nil
}
func (o *runtimeObservation) unavailable() {
	if o.control == nil {
		o.control = &ExecutionControl{Code: "EGRESS_OBSERVATION_UNAVAILABLE"}
		for _, target := range o.pending {
			o.control.Targets = append(o.control.Targets, target)
		}
	}
}

// openRuntimeJournal proves this exact proxy generation supports the protocol.
// An old/misconfigured proxy never silently turns off the static gate.
func openRuntimeJournal(ctx context.Context, path string) (*os.File, error) {
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		if f, err := os.Open(path); err == nil {
			var head [256]byte
			n, _ := f.Read(head[:])
			if end := bytes.IndexByte(head[:n], '\n'); end >= 0 {
				var e runtimeEvent
				if json.Unmarshal(head[:end], &e) == nil && e.Kind == "ready" && e.Version == RuntimeApprovalVersion {
					_, err = f.Seek(0, io.SeekEnd)
					if err == nil {
						return f, nil
					}
				}
			}
			f.Close()
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-deadline.C:
			return nil, fmt.Errorf("runtime approval proxy is not ready")
		case <-tick.C:
		}
	}
}

// observeRuntime invalidates all overlapping executions of a task on a block.
// Deliberately conservative: background processes and concurrent tools cannot
// make a blocked network probe look like a successful foreground command.
func observeRuntime(ctx context.Context, path string, run func(context.Context) (ExecResponse, error)) (ExecResponse, error) {
	f, err := openRuntimeJournal(ctx, path)
	if err != nil {
		return controlledResponse(&ExecutionControl{Code: "EGRESS_OBSERVATION_UNAVAILABLE"}), nil
	}
	defer f.Close()
	execCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := make(chan struct{})
	done := make(chan *runtimeObservation, 1)
	go func() {
		o := &runtimeObservation{pending: map[uint64]string{}, connected: map[string]bool{}}
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()
		for {
			if err := o.read(f); err != nil {
				o.unavailable()
			}
			if o.control != nil {
				cancel()
			}
			select {
			case <-stop:
				if err := o.read(f); err != nil || len(o.partial) > 0 || len(o.pending) > 0 {
					o.unavailable()
				}
				done <- o
				return
			case <-tick.C:
			}
		}
	}()
	res, runErr := run(execCtx)
	close(stop)
	o := <-done
	if o.control != nil {
		return controlledResponse(o.control), nil
	}
	res.RuntimeApproval = RuntimeApprovalVersion
	if runErr == nil && res.ExitCode == 0 && !res.TimedOut {
		for target := range o.connected {
			res.ObservedTargets = append(res.ObservedTargets, target)
		}
		sort.Strings(res.ObservedTargets)
	}
	return res, runErr
}
