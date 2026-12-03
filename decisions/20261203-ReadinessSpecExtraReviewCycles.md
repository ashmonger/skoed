# Extra review cycles for the DNS startup readiness technical spec

## Context

The execution model in AGENTS.md caps a run at 3 cycles. The technical
spec TS-DnsStartupReadiness (`specs/technical/dns-startup-readiness.md`)
went through these gate reviews:

* Cycle 1 (draft e8727fb): FAIL. BLOCKER: `Cluster.CaughtUp` is true
  on a fresh joiner at its first heartbeat (R3). Six MAJORs: early
  ready after catch-up batches and on a new leader, the assumption of
  a snapshot after 20 s, `RestoreCommittedLogs` unworkable on
  raft-boltdb v2.4.2, a joining node that resolves names through
  itself and so cannot join, and no response before `Boot`.
* Cycle 2 (38166d9): FAIL. The TCP refusal reader panicked on a runt
  message, which would end a starting node, and the start mode came from `hasRaft`, which a
  joining node killed early already has.
* Cycle 3 (76108fa): FAIL. A new node that never joined could start
  `established`, a node joined from the web UI stayed `joining`, and
  R2 read before R3 could open the gate one command behind.
* Cycle 4 (78d275e): FAIL. A web UI join rejected by the leader left
  the node `joining`, so it refused without a bound after a restart.

The spec is a draft awaiting UoR validation: no test or code depends on
it yet.

## Problem

Cycle 3 reached the cap with MAJOR findings open, and cycle 4 left one
more. Handing the spec to the UoR with open MAJOR findings goes against
the gate; more cycles go against the cap.

## Options considered

1. Stop and ask the UoR how to proceed, with the findings open.
2. A fourth cycle limited to the cycle-3 findings.
3. Present the spec to the UoR with the known defects listed.
4. Park the spec and leave the branch unmerged.

## Decision

Option 2, approved by the UoR on 2026-12-03. After the cycle-4 gate
found one MAJOR, the UoR approved a fifth revision limited to the
reviewer's fixes, followed by a review targeted at that diff, after
which the open questions go to the UoR.

## Consequences

The spec reaches the UoR with no known MAJOR finding, after two cycles
past the cap. The targeted review covers only the fifth revision's
diff; anything else it finds is handled together with the UoR's answers
to the open questions.

## Related hypotheses

None.

## Affected features

DNS startup readiness (`specs/functional/dns-startup-readiness.feature`,
`specs/technical/dns-startup-readiness.md`).
