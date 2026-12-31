# Remote Control: the usage route

## Purpose

The native channel's call `usage.view`, which gives the phone the Mac's
one usage view: its arguments, the checks before the read, the size and
wait bounds, the typed "not supported", the shared fixture and the
delegated work in the document. Part of the rc module's token usage on
the phone; its purpose, other rules and code map are in rc-usage.md.

## Rules

- rc.R250: `usage.view` is a call of the native channel (rc.R56). Args:
  `period`, `by`, `zone`, `seq` and, for a range, `from` and `to`; also
  `machine`. The answer is the document of `usageview.Read` with the
  owner's usage read (`rc.Owner`'s `Usage`, the owner role fixed) as its
  reader, encoded as every reply (`service.EncodeJSON`): the document
  that `GET /v1/usage/view` gives (local.R77). Nothing is shaped, cut or
  renamed here. `selection`, `zone` and `seq` come back as sent. Tests:
  `TestUsageViewDocument`, `UsageViewTests.callAndRefusals`,
  `ContractTests.nativeChannel` (byte equality with `usageview.Read` for
  the same reader, selection, number and time),
  `TestUsageViewOnThePhoneChannel` (a real daemon: the channel's
  document and the owner socket's, equal member for member after `asOf`,
  the time of each read, is set equal).
- rc.R251: Checks before the read. The caller is the channel key's
  device, checked before each call (rc.R54): a revoked device gets close
  3. A paired device is the owner's (rc.R7); the channel has no scopes,
  and the `view` scope of a machine grant (federation.R86) guards the
  paired machines inside the read. Then, with no usage read made: args
  that are not the route's (400), no `zone` (400: the phone's days are
  its own zone's, so the Mac's zone is never used in its place), a
  `zone` that this Mac does not know (400, usage.R35; no other zone
  replaces it), a selection that is not valid (400, usage.R40), `seq`
  outside 0 to 2^53 (400). Tests: `TestUsageViewChecksBeforeTheRead`,
  `ContractTests.nativeChannel`.
- rc.R252: One message. The reply is one relay message of at most
  1 MiB (rc.R56). `usageview.Read` refuses a document over 256 KiB in
  the encoder that both routes share (usage.R44, 503 here), so a view
  that it gives always fits; the largest view (50 groups and a rest, 90
  days, 17 machines, and the delegated work at its largest, usage.R53;
  every number near the largest) is 141,149 bytes of body and 141,160
  bytes of message (amended 2026-11-14; 75,876 and 75,887 without the
  delegated work). A view is never cut, and a frame is
  never over the bound. Tests: `TestUsageViewFitsOneMessage`,
  `ContractTests.nativeChannel`.
- rc.R253: Wait. One view has 12 s (`UsageViewWait`): it covers the
  read's 8 s for the paired machines (service.R167) and ends before the
  phone's 15 s (rc.R79). A read that does not end is cut there and
  answered 503; the channel stays. Tests: `TestUsageViewWaitBound`,
  `ContractTests.nativeChannel`.
- rc.R254: Not supported is typed. 404 on the channel means "this Mac
  does not have the operation" (rc.R56), which is what a Mac of an older
  build answers to `usage.view`. This route never answers 404: a machine
  that the selection names and the Mac does not know is a bad selection
  (400), a failed read is 503. So the phone reads 404 as "needs a newer
  Cuejack" from the status alone, never from the sentence. Tests:
  `TestUsageViewNotSupportedIsTyped`, `UsageViewTests.callAndRefusals`,
  `ContractTests.nativeChannel`.
- rc.R255: One model, checked from the Go side. The file
  the phone app's usage-views.json
  holds 20 reply bodies of this route over the synthetic record
  sets (`usageview/viewtest`). `TestUsageViewFixture` fails when the file
  is not what the route answers now (write it again with
  `CUEJACK_USAGE_FIXTURE=write`). The Swift model (`UsageView`) decodes
  each and encodes it to the same document, member for member, so a
  member that the Go view gains and the model lacks fails
  (`UsageViewTests.modelHoldsTheWholeDocument`, `members`). The contract
  test reads the route on a real daemon (`ContractTests.nativeChannel`).
- rc.R286: The delegated work. The route's document has `delegation`
  (usage.R52) as the view gives it, for the same selection and zone; no
  other argument asks for it. The Swift model holds it as data
  (`UsageDelegation`, with `tasks` of a day and `today` written as null
  as the Mac writes them), so rc.R255's round trip covers its members.
  The Agents page draws it
  (rc.R288-R294, amended 2026-11-14). The fixture's 20 bodies have it
  from the synthetic delegated work of `viewtest.Tasks`, three of them
  from its own states (`viewtest.Work`: the first week, no task today,
  no task).
  Tests: `TestUsageViewFixture`,
  `UsageViewTests.modelHoldsTheWholeDocument`, `delegatedMembers`,
  `UsageViewTests.viewOfALaterBuild`.

## Code map

- `internal/rc/usage.go`: `usageOp`, `Usage`, `UsageViewWait`.
- the phone app's Usage.swift: `UsageView`,
  `UsageSelection`, `OwnerClient.usageView`.
