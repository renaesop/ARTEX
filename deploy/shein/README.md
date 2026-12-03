# SHEIN retest network policy

This directory preserves the deployment-specific retest policy from the verified
`retest-session-20261203.1` release. It belongs to this fork and is not part of the
upstream `codex/retest-sandbox` PR.

`ARTEX_SHEIN_RETEST_UNRESTRICTED=1` allows networking for database-backed
`retester` conversations only. The policy checks the canonical conversation ID
and its retest record, keeps a separate `retest-<conversation-id>` sandbox, and
cleans up its runtime after the turn. Ordinary conversations retain their
configured target gate. The patch includes the deployed policy tests.

The patch is an archive for rebasing this fork's deployment overlay, not a
standalone patch for clean upstream. It requires the existing SHEIN runtime
approval and unrestricted-egress interfaces. Its integration points are
`conversationNetworkContext` in the conversation runner and
`sheinRetestSandboxAllowed` in the sandbox connection-approval handler.
Keep those deployment hooks when integrating the generic upstream support.

Upstream instead derives egress from the source task's operator-approved scope
and denies unscoped network access. Do not copy the unconditional egress callbacks
into the upstream PR. Archiving this policy does not change the running deployment.
