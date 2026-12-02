# Direct fix for the 8 KB write body limit of the audit middleware

## Context

Creating an inline blocklist of more than about 250 domains through the
API fails with:

```
invalid JSON: unexpected EOF
```

The chain, in `apps/skoed/internal/api/`:

1. Every authenticated request goes through `auditMiddleware`
   (`app.go`, `r.Use(a.auditMiddleware)`), which comes before
   `requireWrite`, `WriteForwardMiddleware` and the handlers.
2. For each write (POST, PUT, PATCH, DELETE), `auditMiddleware` read the
   body with `io.ReadAll(io.LimitReader(r.Body, 8*1024))` to keep a copy
   for the audit record (`audit_middleware.go:34-39` before the fix).
3. It then replaced `r.Body` with a reader over that copy only, so the
   rest of the body was dropped.
4. The handler decodes that body (`decodeJSON`, bounded at 4 MiB by
   `maxJSONBody`). A JSON body over 8 KB is cut in the middle, the
   decoder hits the end of the input and the handler answers 400
   "invalid JSON: unexpected EOF". An inline blocklist of 1,000 domains
   is a ~30 KB body.

The same cut applies to every authenticated write. A JSON write over
8 KB is refused, a configuration import (`POST /api/v1/config/import`,
multipart, 32 MB) over 8 KB fails to parse, and a custom block page
template (`PUT /api/v1/blockpage/template`, raw HTML, 1 MiB limit) over
8 KB is stored cut at 8 KB without any error. The limit dates from the
audit log (18acfaa, M5.2, 2026-06-08), so every release since v0.1.0
has it.

No other middleware or handler replaces `r.Body` with a bounded copy.
`WriteForwardMiddleware` and `LeaderForward` read the whole body before
forwarding it to the leader, and the handlers that bound a body
(`decodeJSON`, `PutBlockPageTemplate`) do it for their own use.

## Problem

Rule 5 requires a validated functional specification before code. The
UoR asked on 2026-12-02 to fix the group-2 bugs of `TODO.md` directly.
The behavior is already specified by `FS-BlocklistAddManual`
(`specs/functional/blocklist-management.feature`): an admin creates a
blocklist with manually entered domains and queries for them are
blocked. The scenario does not bound the number of domains, and the
8 KB cut breaks it above about 250 domains.

## Options considered

1. **Keep a bounded copy and pass on the whole body.** The middleware
   reads up to 4 MiB (`auditBodyCapture`, the value of `maxJSONBody`)
   for the audit record and gives the handler a reader that returns
   that copy, then the rest of the original body. The handler receives
   the body unchanged whatever its size and applies its own limit. The
   audit target and diff summary are read from the whole body of any
   JSON request a handler accepts.
2. **Same as 1 with an 8 KB copy.** Uses less memory per request, but a
   JSON body over 8 KB can no longer be parsed for the audit record,
   so the target loses its id (`blocklists` instead of
   `blocklists:big`) and the diff summary is empty.
3. **Copy the body as the handler reads it** (`io.TeeReader` into a
   bounded buffer). Avoids reading ahead of the handler, but the copy
   is incomplete when the handler stops early or fails, and the target
   loses its id in the same cases as option 2.

## Decision

Option 1. The 4 MiB copy is the size the handlers already hold in
memory when they decode a JSON body, and the route group is
authenticated. The fix is made on `fix/audit-body-limit`.

No retroactive functional scenario is owed: `FS-BlocklistAddManual`
covers the behavior, and its acceptance test
`TestBlocklistAddManualLargeList` creates a list of 1,000 domains.

## Consequences

* A write body of any size reaches its handler unchanged; the
  handler's own limit (`maxJSONBody`, the 32 MB multipart limit, the
  1 MiB template limit) decides what is refused.
* A custom block page template over 8 KB is no longer stored cut.
* The audit middleware holds up to 4 MiB per authenticated write in
  memory, up from 8 KB.
* The exception is for this fix only. It does not lift Rule 5 for any
  other work.

## Related hypotheses

None.

## Affected features

* `apps/skoed/internal/api/audit_middleware.go` — `auditMiddleware`
* Blocklist management (`specs/functional/blocklist-management.feature`,
  `FS-BlocklistAddManual`), and every authenticated write route
* M5.2 audit log, which added the 8 KB copy
* `AGENTS.md` Rule 5 — the rule excepted here
