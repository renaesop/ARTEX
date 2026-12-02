package sandbox

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const RuntimeApprovalVersion = 1
const EnvRuntimeApproval = "ARTEX_RUNTIME_TARGET_APPROVAL"
const RuntimeApprovalPath = "/api/sandbox/connection-approval"

// ConnectionRequest contains only the actual destination, never script text or payloads.
type ConnectionRequest struct {
	TaskID   string `json:"task_id"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	IP       string `json:"ip"`
	Protocol string `json:"protocol"`
}

type ConnectionDecision struct {
	Allowed   bool   `json:"allowed"`
	Code      string `json:"code,omitempty"`
	PendingID int64  `json:"pending_id,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// TaskApprovalToken cannot authenticate to the runner API or another task.
func TaskApprovalToken(secret, taskID string) string {
	h := hmac.New(sha256.New, []byte(secret))
	_, _ = io.WriteString(h, "artex-runtime-target-v1\x00"+taskID)
	return hex.EncodeToString(h.Sum(nil))
}

type ExecutionControl struct {
	Code      string   `json:"code"`
	Targets   []string `json:"targets,omitempty"`
	PendingID int64    `json:"pending_id,omitempty"`
}

func (c *ExecutionControl) Message() string {
	return fmt.Sprintf("[ARTEX PLATFORM CONTROL: %s] This execution was interrupted by platform egress control, not by the target. Affected destinations: %s. Its output, errors, exit status and elapsed times are invalid observations and have been withheld. Do not infer target slowness, unavailability, filtering, or a timing vulnerability; do not record facts, findings or coverage from this execution. Earlier steps may already have had side effects. Files or artifacts written by this interrupted execution are also unverified; do not use their measurements as evidence. Approval only grants a destination: it does NOT resume or replay this script. After approval, inspect any earlier side effects and issue a NEW, minimal test for the affected destination; use only that fresh result as evidence. Never replay the whole script automatically.", c.Code, strings.Join(c.Targets, ", "))
}

func controlledResponse(c *ExecutionControl) ExecResponse {
	// Stderr also protects older callers that do not decode the structured control.
	return ExecResponse{ExitCode: 125, Stderr: c.Message(), Control: c, RuntimeApproval: RuntimeApprovalVersion}
}

type runtimeEvent struct {
	Kind    string            `json:"kind"`
	ID      uint64            `json:"id,omitempty"`
	Target  string            `json:"target,omitempty"`
	Control *ExecutionControl `json:"control,omitempty"`
	Version int               `json:"version,omitempty"`
}

// RuntimeAuthorizer's journal is mounted in the proxy and runner, never the worker.
// A begin is written BEFORE the control RPC. Missing completions invalidate the
// execution too, including a dead/unreachable approval service or proxy crash.
type RuntimeAuthorizer struct {
	URL, Token, TaskID string
	Client             *http.Client
	file               *os.File
	mu                 sync.Mutex
	next               atomic.Uint64
	Fatal              func(error)
}

func NewRuntimeAuthorizer(endpoint, token, taskID, journal string) (*RuntimeAuthorizer, error) {
	if endpoint == "" || token == "" || taskID == "" || journal == "" {
		return nil, fmt.Errorf("incomplete runtime approval configuration")
	}
	f, err := os.OpenFile(journal, os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return nil, err
	}
	a := &RuntimeAuthorizer{URL: endpoint, Token: token, TaskID: taskID, file: f,
		Client: &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	return a, nil
}

// Ready is emitted only after the proxy has bound all of its listening sockets.
func (a *RuntimeAuthorizer) Ready() error {
	return a.write(runtimeEvent{Kind: "ready", Version: RuntimeApprovalVersion})
}
func (a *RuntimeAuthorizer) Close() error { return a.file.Close() }
func (a *RuntimeAuthorizer) write(e runtimeEvent) error {
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	_, err = a.file.Write(append(raw, '\n'))
	if err != nil && a.Fatal != nil {
		a.Fatal(err)
	}
	return err
}

func (a *RuntimeAuthorizer) decide(ctx context.Context, in ConnectionRequest) ConnectionDecision {
	unavailable := ConnectionDecision{Code: "TARGET_GATE_UNAVAILABLE"}
	raw, err := json.Marshal(in)
	if err != nil {
		return unavailable
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, a.URL, bytes.NewReader(raw))
	if err != nil {
		return unavailable
	}
	r.Header.Set("Authorization", "Bearer "+a.Token)
	r.Header.Set("Content-Type", "application/json")
	resp, err := a.Client.Do(r)
	if err != nil {
		return unavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return unavailable
	}
	var out ConnectionDecision
	if json.NewDecoder(io.LimitReader(resp.Body, 32<<10)).Decode(&out) != nil {
		return unavailable
	}
	if !out.Allowed && out.Code == "" {
		return unavailable
	}
	return out
}

func (p *EgressPolicy) runtimeDial(ctx context.Context, host string, port int, protocol string) (net.Conn, netip.Addr, error) {
	a := p.Runtime
	target := net.JoinHostPort(host, strconv.Itoa(port))
	id := a.next.Add(1)
	if err := a.write(runtimeEvent{Kind: "begin", ID: id, Target: target}); err != nil {
		return nil, netip.Addr{}, err
	}
	blocked := func(ip netip.Addr, d ConnectionDecision) (net.Conn, netip.Addr, error) {
		c := &ExecutionControl{Code: d.Code, Targets: []string{target}, PendingID: d.PendingID}
		if err := a.write(runtimeEvent{Kind: "blocked", ID: id, Target: target, Control: c}); err != nil {
			return nil, ip, err
		}
		p.logDecision(host, port, ip.String(), protocol, "platform_blocked", 0)
		return nil, ip, fmt.Errorf("%s", c.Message())
	}
	if port < 1 || port > 65535 {
		return blocked(netip.Addr{}, ConnectionDecision{Code: "EGRESS_POLICY_BLOCKED"})
	}
	// Resolution and the final dial use the same address. The panel applies live
	// task policy to this exact address, including explicit trusted-task overrides.
	ip, err := p.runtimeResolve(ctx, host)
	if err != nil {
		return blocked(ip, ConnectionDecision{Code: "EGRESS_RESOLUTION_UNAVAILABLE"})
	}
	d := a.decide(ctx, ConnectionRequest{TaskID: a.TaskID, Host: host, Port: port, IP: ip.String(), Protocol: protocol})
	if !d.Allowed {
		return blocked(ip, d)
	}
	if err := a.write(runtimeEvent{Kind: "accepted", ID: id, Target: target}); err != nil {
		return nil, ip, err
	}
	dial := p.Dialer
	if dial == nil {
		dial = (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	}
	conn, err := dial(ctx, "tcp", net.JoinHostPort(ip.String(), strconv.Itoa(port)))
	if err == nil {
		if e := a.write(runtimeEvent{Kind: "connected", ID: id, Target: target}); e != nil {
			conn.Close()
			return nil, ip, e
		}
	}
	return conn, ip, err
}

func (p *EgressPolicy) runtimeResolve(ctx context.Context, host string) (netip.Addr, error) {
	h := strings.TrimSuffix(strings.TrimSpace(host), ".")
	if ip, err := netip.ParseAddr(strings.Trim(h, "[]")); err == nil {
		return ip.Unmap(), nil
	}
	ips, err := p.resolve(ctx, h)
	if err != nil || len(ips) == 0 {
		return netip.Addr{}, fmt.Errorf("runtime DNS resolution failed")
	}
	// Prefer a public/explicitly scoped address, like ResolveAndCheck. The live
	// panel still checks it; stale proxy allowlists cannot authorize an address.
	for _, ip := range ips {
		if p.ipInScopeCIDR(ip) || !isDefaultDeniedAddr(ip) {
			return ip.Unmap(), nil
		}
	}
	return ips[0].Unmap(), nil
}

// AllowsResolved checks policy without another DNS lookup. approval is a grant
// for this exact destination; it does not override private-address restrictions.
func (p *EgressPolicy) AllowsResolved(host string, ip netip.Addr, approval bool) bool {
	if !ip.IsValid() {
		return false
	}
	if isDefaultDeniedAddr(ip) && !p.ipInScopeCIDR(ip) {
		return false
	}
	if approval {
		return true
	}
	if _, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		return p.ipInScopeCIDR(ip)
	}
	return p.domainAllowed(host)
}
