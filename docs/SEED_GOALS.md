# Amigos Share seed goals

JackUI estimates progress locally. Membership in an announce list does not mean
the tracker accepted an announce. The watcher never changes a torrent or
requests a seed. Reaching the goal does not end seeding.

The authenticated GET /api/downloads/seed-goals returns only the caller's
visible goals. The API re-evaluates a read-only snapshot, not a cached
fulfillment flag. A missing goal is not proof of fulfillment. See openapi.yaml
under docs/api for the response schema.

## Accounting

- Completion cutoff: 2026-09-26; partial start cutoff: 2026-12-07 (both
  midnight UTC−03). Partial eligibility needs strictly more than 10% of the
  torrent. A nonzero lower bound without total size is only possible risk.
- Migration 0047 keeps one ledger per owner and hash. Progress v1 is a version
  byte then sorted big-endian int32 index/int64 maximum pairs. Index −2 is a
  whole lower bound, not additional bytes. Index −1 cannot earn credit.
- A pending addition masks fulfillment. Removing it retains its maxima.
  A new completion resets the balance; initial_complete holds the local row
  IDs observed complete at tracking start until they settle. Linked rows and
  synthetic seed rows are not evidence of another transfer.
- Every minute an elected primary checks the loaded opening, owner's effective
  selection and overlapping verified pieces. Samples spanning more than 120 s,
  changes of opening or selection, and overlapping intervals earn nothing.
  Loss of proof advances a persisted continuity counter, so an older sample
  on another primary cannot bridge the interruption.
  Upload deltas belong to the opening, not individual files. No historical
  time or upload is inferred. The margin is 76 hours or ratio 1.05.
- A verified direct publication counts even without a seed request. Only the
  primary's read counters contribute partial publication progress. After the
  last source is removed, the ledger remains for 14 days.
- The first scoped verification can bootstrap a missing ledger. Subsequent
  closes insert just the earned index in `seed_goal_indices` and settle credit
  in the verification transaction. Readers use this indexed selection and
  verified sources; the next bulk write refreshes `selected` and packed progress.
  Duplicate destinations do not reset credit.
- After a 15 minute boot grace, a stopped episode can alert at 3 and 18 hours.
  The feed and warning level commit together. Web Push is best effort after
  commit. Open /downloads for the affected goals.

## Verification and rollback

With an isolated JACKUI_TEST_DATABASE_URL, run
`go test -p 4 ./internal/seedgoal -run TestGoalPackPlan -v -bench GoalPack`.
The fixture has 14,000 local rows and 14,000 staged publication rows for the
same indices, not 14,000 linked remote files. It logs two ticks and EXPLAIN
(ANALYZE, BUFFERS) for the three bulk reads. It does not model engine I/O.

Roll back the application first. Keep the ledger for recovery. Only run the
down migration after a backup and explicit approval; it discards goal history.
