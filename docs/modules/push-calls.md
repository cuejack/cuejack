# Push: what the Mac answers a device's push calls

## Purpose

The two rules of the push module that a paired device depends on: how
the Mac names itself in the answers of the push calls, and how it orders
a device's writes. The calls are rc-devices.md (rc.R239-R241), the
ledger write task-push.md (task.R211), the phone's side rc-push.md
(rc.R274, R275). The rest of the module is push.md. Split from push.md
on 2026-11-14 (page size); the rule ids are kept.

## Rules

- push.R21: The answer of the three push calls (rc.R239-R241) has
  `machine`: this Mac's ledger machine id, the value of `cj.machine` and the
  id by which the app holds the pairing (rc.R419). The id is no secret. Tests:
  `TestChannelPush`, `PushTests.callsAndState`,
  `PushDesk.registersOnEachPairedMacAtEachStart`.
- push.R22: The Mac orders a device's push writes, so no client has to.
  `push.register` and `push.unregister` carry `seq`, a whole number from
  0 to 2^53; a call without it is 400. The ledger applies a write only
  when its number is greater than the device's last applied one
  (task.R211). Calls may overlap and arrive in any order (rc dispatches
  each on its own): the greatest number holds. The answer has the state
  that holds, `seq` (the number the Mac holds) and `outcome`:
  - `applied`: the Mac holds this write, which means its number and the
    state it asked for (this token and environment, or no token). That
    is a write applied now, and an exact repeat of the write it holds.
  - `superseded`: the write changed nothing and is not what the Mac
    holds. The Mac has a greater number; or it has this number for
    another write (another token, another environment, the other call);
    or Apple ended the token since (push.R11).
  An equal number alone is not `applied`: the service compares the write
  with the state that holds (it has the token and the environment; an
  unregister at the number of a held registration is no repeat). No copy
  of the write is stored for this. The comparison answers by what the
  Mac has now, which is what a client needs: a repeat of a registration
  whose token Apple ended is `superseded` and restores nothing, and the
  client then sends its wish with a greater number. One case reads as
  `applied` without having been applied: an unregister at the number of
  a registration whose token Apple ended; the Mac holds no token, which
  is what that write asked for. Tests: `TestChannelPush`,
  `TestPushEqualNumberIsAppliedOnlyForAnExactRepeat`,
  `TestPushNumberBoundsOnTheWire`, `TestPushWritesGoByNumber`,
  `TestPushAnswerIsOneLedgerState`, `PushTests.callsAndState`,
  `GateSystem.registrationLandingAfterForgetLeavesNoToken`
  (task-push.md).

## Code map

- `internal/service/push.go`: `PushState` (`Machine`, `Seq`, `Outcome`),
  `pushWritten`, `RegisterPush`, `UnregisterPush`.
- `internal/task/pushes.go`: `RegisterPush`, `UnregisterPush`,
  `EndPushToken` (task-push.md).
