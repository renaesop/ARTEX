package server

import (
	"crypto/subtle"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/sandbox"
)

// This one internal route has its own task-scoped authentication. The derived
// bearer cannot access any operator API and is never mounted in the worker.
func (s *Server) sandboxConnectionApproval(w http.ResponseWriter, r *http.Request) {
	var req sandbox.ConnectionRequest
	if json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req) != nil || sandbox.ValidateTaskID(req.TaskID) != nil {
		writeErr(w, 400, "invalid connection")
		return
	}
	secret := s.runtimeApprovalSecret
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if secret == "" || os.Getenv(sandbox.EnvRuntimeApproval) != "1" || subtle.ConstantTimeCompare([]byte(token), []byte(sandbox.TaskApprovalToken(secret, req.TaskID))) != 1 {
		writeErr(w, 401, "unauthorized")
		return
	}
	if len(req.Host) > 253 || req.Port < 1 || req.Port > 65535 {
		writeErr(w, 400, "invalid destination")
		return
	}
	ip, err := netip.ParseAddr(req.IP)
	if err != nil {
		writeErr(w, 400, "invalid address")
		return
	}
	id, err := strconv.ParseInt(req.TaskID, 10, 64)
	if err != nil || s.m == nil || s.m.pg == nil || s.m.interceptor == nil {
		writeErr(w, 503, "target gate unavailable")
		return
	}
	task, err := s.m.pg.GetTask(id)
	if err != nil || task == nil {
		writeErr(w, 503, "task unavailable")
		return
	}
	if task.UnrestrictedEgress {
		writeJSON(w, 200, sandbox.ConnectionDecision{Allowed: true})
		return
	}
	// A current operator grant is required for private/metadata addresses even
	// when a human approved a public hostname that later changes its DNS answer.
	info := taskSandboxRunInfo(s.m.pg, s.engine.sandboxDataDir, req.TaskID)
	policy, err := sandbox.NewEgressPolicy(req.TaskID, info.ScopeDomains, info.ScopeCIDRs, nil)
	if err != nil {
		writeErr(w, 503, "scope unavailable")
		return
	}
	policy.DomainRules = info.ScopeDomainRules
	if !policy.AllowsResolved(req.Host, ip, task.TargetGate) {
		writeJSON(w, 200, sandbox.ConnectionDecision{Code: "EGRESS_POLICY_BLOCKED", Reason: "destination is outside the task's egress policy"})
		return
	}
	scope := intercept.TargetScope{TaskID: req.TaskID, Enabled: func() bool { return task.TargetGate }, Interceptor: s.m.interceptor}
	ctx := intercept.WithTaskContext(r.Context(), req.TaskID, "sandbox", nil)
	res := s.m.interceptor.CheckConnection(ctx, scope, net.JoinHostPort(req.Host, strconv.Itoa(req.Port)), ip)
	writeJSON(w, 200, sandbox.ConnectionDecision{Allowed: res.Code == "", Code: res.Code, PendingID: res.PendingID, Reason: res.Reason})
}
