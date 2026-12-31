# Usage wire fixtures of earlier builds

Captured on 2026-11-13 from each build's own daemons in temporary state
(two machines of the federation test rig, paired, no task), by a
throwaway test that is not in the repository. Tests:
`TestUsageMixedVersions` (service.R168) reads them.

- `rc1-2816-*`: ledger step 90.
- `rc1-2790-*`: ledger step 89, the build before it.

Files of each build:

- `federation-usage.status`, `.body`: the status line, the content type
  and the body it answers to `GET /v1/federation/usage?shape=1&by=day&limit=200`
  from a paired machine, after admission. Neither build has the call.
- `owner-usage-by-day.json`: its owner's `GET /v1/usage?by=day`, the
  read shape of that build. No build sends it to another machine; the
  tests use it as an answer that this build must not read in part.
