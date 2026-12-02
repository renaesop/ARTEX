# Runtime target approval

Enable `ARTEX_RUNTIME_TARGET_APPROVAL=1` on the panel, and set the runner's
`ARTEX_APPROVAL_URL=http://panel:8787/api/sandbox/connection-approval` and
`ARTEX_CONTROL_NET` to its existing internal panel/runner network. Panel and
runner use the same `ARTEX_RUNNER_TOKEN`. Upgrade panel, runner and egress proxy
together. The runner capability check and a per-generation proxy readiness
journal fail closed when an older component is present.

Only runner-backed Bash and custom command/Python execution delegate target
extraction to the proxy. Command deny/ask rules still apply. HTTP, CONNECT and
SOCKS5 TCP connect destinations pass the same check; headers, bodies, payloads,
version strings and text in heredocs are never interpreted as destinations.
Approval uses the original host and the exact selected IP; the proxy dials that
IP without resolving again. Current task allow rules (including wildcards),
block rules, pins and private-address restrictions are checked by the panel.
An explicit target approval grants that public destination, without widening
private/metadata access or overriding a block rule.

The proxy never waits for a human. It records a trusted begin/decision receipt
outside the worker filesystem and refuses an unapproved connection immediately.
The runner invalidates every overlapping execution for that task and stops the
captured worker, including background descendants. It withholds stdout, stderr,
exit status and timing observations and returns structured platform control.
Incomplete receipts, failed approval RPCs and missing proxy capability also
fail closed. Earlier script side effects and workspace files can remain.

Approval only creates a target grant. There is no command queue, saved script,
resume hook or automatic replay. The model is instructed to inspect earlier
side effects and issue a new minimal test after approval. A panel-owned durable
ledger prevents fact/finding/coverage/evidence writes until new successful
network execution covers the interrupted destinations. Approval, local `true`,
failed/unrelated probes and older concurrent executions cannot clear it. Only
fresh observations are eligible; the discarded output never becomes evidence.
Platform blocks have a separate G5 attribution.

## Trusted tasks

Task detail → Interception approval → Task network access has **Trusted task:
allow all outbound destinations** (`PATCH /api/tasks/{id}` with
`unrestricted_egress`). It defaults to false and is operator-only. Enabling it
bypasses target approval, domain/IP/CIDR allow/block rules and private-address
restrictions for that task's new connections. It does not modify `target_gate`,
so disabling it restores the prior gate setting. It does not inherit to other
tasks, replay scripts, or grant evidence validity to an interrupted execution.
The proxy still transports supported protocols and container isolation remains.

Verification uses synthetic local HTTP/TLS endpoints and an isolated PostgreSQL
instance. `TestRuntimeDockerIntegration` is opt-in with
`ARTEX_RUNTIME_TEST_PROXY_IMAGE`, `ARTEX_RUNTIME_TEST_WORKER_IMAGE`,
`ARTEX_RUNTIME_TEST_BRIDGE` and `ARTEX_RUNTIME_TEST_CONTROL_NET`; it creates only
throwaway workers and proves side effects are not replayed and background
processes are stopped.
