# Drive package seeding and tracker controls

## Applying the change

Deploy migration 0040 with the application. Upgrade both the API node and the
primary worker. An older worker does not report its seed location. An older API
cannot accept package seed requests. Leave the migration in place when rolling
back the application while a batch is active. Its down migration deletes the
batch order history, tracker domain associations and worker heartbeat.

## What each command affects

The authenticated owner can call POST or DELETE on
`/api/publication/packs/:hash/seed` with `accountId` and `logicalId` in the JSON
body. The result reports the number of existing rows changed. Even zero changes
can set the decision for the remainder of a batch that is already running.
A later batch starts with its own defaults. The per-file controls remain available.

The primary can start a Drive seed once all files of that torrent have been
published, verified, requested and found on the enabled destination mount.
An incomplete selection cannot supply all boundary pieces. Withdrawing a file
can therefore unlink the entire pack. Uploads continue independently. A seed
request, a linked download and an upload to a connected peer are different states.

The domain filter groups loaded items across status tabs. A multi-tracker hash can
appear in several groups. Commands act on whole torrents and can affect peers from
all trackers on those torrents. The global toolbar is hidden during filtering.
The operations use existing owner-scoped download and publication APIs. Local
active torrents use the existing shared stream pause and resume controls. Group
operations are sequential, with partial failure reporting. Keep the page open
until they finish. Closing the page does not cancel a submitted package order.

New direct publications retain only domains from the owner's supplied magnet.
Older packs may have no identified domain after their local download and live
torrent disappear. Never reconstruct a private account association from another
user's cached announce URLs. The information panel omits passkeys and shows peer
network prefixes. Scrape statistics require the caller's own library magnet.

## Operational limits

The seed worker reports its node while holding the reconciliation lock. The
destination API stops showing that heartbeat after three minutes. This is the
worker for the destination, independent of the selected upload node. The edge
has no completed-file resolver or downloads worker. Enabling the entire primary
queue on an edge would duplicate downloads and race file moves.

The Amigos Share warning is advisory. The tracker alone can attribute elapsed
seed time, ratio, exceptions and penalties to an account. A local connection,
a shared swarm counter or elapsed time since file completion cannot prove
credit. Check the tracker before interrupting seeding. The cutoff dates in the
UI use Brazilian local time.

## Verification

Use an isolated test database. Exercise `TestPackSeedOrders`,
`TestPGIntentsPendingTorrent`, `TestLocalSeedPartialLifecycle` and
`TestStartLocalSeed`. Run `web/e2e/drive-pack.spec.ts` against a built SPA.
The browser spec intercepts API calls and checks confirmation, domain selection
and request counts at mobile and desktop widths. It does not contact a tracker
or alter a real Drive destination.
