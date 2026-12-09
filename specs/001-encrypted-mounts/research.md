# Phase 0 Research: Encrypted Mounts

Decisions below are only frozen after the measurements. Each item names the question, the method,
and what it decides.

## R1 — Observed write pattern (decides protected-unit size and memory bound)

**Question**: what sizes, alignments and ordering does anacrolix `WriteAt` produce on the storage
seam during a real download, and how many partially written units can be in flight?

**Method**: temporary `storage.ClientImpl` wrapper that logs `WriteAt(offset, len)` and
`MarkComplete(pieceIndex)` for a real multi-file torrent (single-file movie, season pack) with
`PieceCompletion` shared. Aggregate a histogram of write sizes, gap distribution, and concurrent
incomplete units.

**Decides**: protected-unit size (16 KiB class vs 64 KiB class), whether units must be padded, and the
in-memory cap for partially written units. Fallback if units are frequently partial and numerous:
spill completed sub-units to the local stream dir, never to the encrypted mount.

## R1 measurement so far

anacrolix documents its chunk size as "usually 16 KiB" (`config.go`), and BEP 3 caps
blocks at 16 KiB. The format therefore uses a 16 KiB protected unit; a real-torrent
histogram is still due before the format is frozen (T016 benchmark exists).

Local seal/open numbers (amd64, i7-6700K): seal 2.75 GB/s, open 3.76 GB/s, sequential
container read 2.0 GB/s. ARM numbers decide SC-004.

## R2 — Throughput and playback latency on ARM (freezes SC-004)

**Question**: what is the real cost of sealing and opening on the ARM CI node?

**Method**: micro-benchmark (`go test -bench`) for seal/open at the chosen unit size; then one real
playback (direct play + HLS transcode) over an encrypted fixture, measuring first-byte and start time
against a plaintext fixture of the same file.

**Decides**: the SC-004 thresholds (currently proposed: ≥ 70% sequential throughput, ≤ 1 s added start).
If the margin is thin, the plan requires an additional read cache of decrypted units before merge.

## R3 — Sparse and padded units on real mounts

**Question**: do padded units and sparse holes behave on ext4, NFS and rclone/FUSE?

**Method**: write a 20 GB container with only a few units present on each filesystem; check allocated
blocks, `stat` size, random reads through the codec, and behavior after a hard kill; repeat with
`--vfs-cache-mode full` on the rclone mount.

**Decides**: whether padded units are acceptable (preferred: fixed mapping without a bitmap) or the
format needs a per-unit presence bitmap. Also decides the documented `--vfs-cache-mode` requirement.

## R4 — Name codec at scale

**Question**: cost and collision margin of keyed name digests plus an encrypted per-directory index.

**Method**: build 10k-entry directories with 255-byte names, non-ASCII, case-only differences and
duplicate candidates; measure listing time, index size, and confirm the digest's fixed length removes
long-name constraints.

**Decides**: digest length/encoding, index format (one sealed file per directory vs append-only), and
whether directory listing needs pagination at 10k entries.

## R5 — Direct-path consumers through a loopback source

**Question**: can ffprobe/ffmpeg, thumbnails and subtitle extraction consume the decrypted view over
loopback Range with acceptable latency?

**Method**: reuse the existing `serveSource` pattern with a decrypted `io.ReadSeeker`; measure added
first-frame latency for thumbnails and embedded-subtitle extraction on a large MKV.

**Decides**: whether the direct-path consumers switch to loopback universally or only for encrypted
mounts (preferred: only encrypted mounts, keeping plaintext fast paths untouched).

## R6 — Existing consumers audit

**Question**: which non-test paths read media bytes and would silently consume ciphertext?

**Method**: inventory from the plan's audit (play/HLS, thumbnails, subtitles, text, preview, content
hashing, dedup, local cache copy, uploads, promote, publication/Drive upload, edge relay, seeding).

**Decides**: the mandatory task list for US2; anything not converted must fail loudly, never serve
ciphertext as media.

## R7 — Rotation and migration ownership

**Question**: how to keep exactly one owner of rotation and migration across instances and restarts?

**Method**: reuse the existing node-lease/fencing primitives (`internal/nodelease`,
`internal/publicationintent` patterns) on the new job tables; verify with a two-process test.

**Decides**: job claiming and resumability model (DB lease + heartbeat, same as existing jobs).

## Open items carried into design

- Backoff and ordering between migration and active downloads on the same mount.
- Whether the per-directory index needs a compacted form before 10k entries.
- Interaction with the existing dedup hard-link logic when one side is encrypted (no hard links
  across encryption settings; content comparison must decrypt).
