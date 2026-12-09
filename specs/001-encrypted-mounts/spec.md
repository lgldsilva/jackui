# Feature Specification: Encrypted Mounts

**Feature Branch**: `001-encrypted-mounts`

**Created**: 2026-12-08

**Status**: Draft

**Input**: User description: "Deixar o arquivo de download encriptado com uma chave do usuário, compartilhável entre usuários, para que quem acessa o volume diretamente fora do JackUI não consiga ler." Decisions taken in review: encryption covers content and file/directory names; no plaintext on the encrypted volume at any moment (including during download); keys are per user and held by the server under a master key from environment configuration; volume-level encryption tools are complementary, not replaced.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Admin turns on encryption for a mount (Priority: P1)

An administrator marks a mount as encrypted. From that moment everything JackUI writes to that mount is unreadable to anyone who inspects the volume directly (another machine, a backup, a cloud provider, a shared NAS), while browsing and playback inside JackUI are unchanged.

**Why this priority**: This is the whole point of the feature. Without it there is no value; every other story refines the same mount.

**Independent Test**: Enable encryption on an empty mount, download one item into it, then inspect the volume with JackUI stopped: no readable content and no readable file or directory names are recoverable. Inside JackUI the same item browses, plays and seeds normally.

**Acceptance Scenarios**:

1. **Given** a mount with encryption enabled and no files, **When** a user downloads a torrent into it, **Then** the volume contains no plaintext of the media and no readable file or directory name, and the download completes with the expected size and integrity check.
2. **Given** the same downloaded item, **When** the user plays it inside JackUI, **Then** playback, seeking and transcoding behave the same as for a plaintext mount.
3. **Given** a mount without encryption enabled, **When** the same flow runs, **Then** nothing changes (behaviour and on-disk layout are exactly as today).
4. **Given** encryption is enabled on a mount that already holds plaintext files, **When** the user browses it, **Then** the existing plaintext files stay listed and playable (see Assumptions) and only new writes are encrypted.

---

### User Story 2 - Everyday use is unchanged (Priority: P2)

A user works with files in an encrypted mount exactly as in a plain one: downloads while streaming, thumbnails, subtitles, archive preview, text/NFO editing, rename, move between folders and mounts, delete, duplicate detection, favourites, and seeding after completion.

**Why this priority**: An encrypted mount that breaks half the product is not usable; parity is what makes story 1 adoptable.

**Independent Test**: Run the existing feature regression suite against files stored in an encrypted mount and compare behaviour with a plaintext mount.

**Acceptance Scenarios**:

1. **Given** a download still in progress in an encrypted mount, **When** the user starts playing it, **Then** playback starts and streams without waiting for completion.
2. **Given** a completed item in an encrypted mount, **When** the user opens thumbnails, extracts subtitles (embedded or sidecar), previews an archive, or opens and saves a text/NFO file, **Then** each works with the real content.
3. **Given** an item in an encrypted mount, **When** the user renames it or moves it to another encrypted folder or another encrypted mount, **Then** the file remains readable only inside JackUI and its content is unchanged.
4. **Given** a completed item in an encrypted mount, **When** the service restarts, **Then** seeding resumes, integrity is re-verified, and pieces are not re-downloaded.
5. **Given** two files with identical content, one plaintext and one encrypted, **When** duplicate detection runs, **Then** the result is correct and the plaintext copy is not reported as a byte-identical duplicate of the encrypted one unless the content really matches.
6. **Given** an item in an encrypted mount, **When** it is offered as an import destination for external automation (*arr), **Then** the integration refuses with a clear error instead of importing unreadable files.

---

### User Story 3 - Sharing an encrypted mount between users (Priority: P3)

Several users share an encrypted mount. A file downloaded by one user is playable by the others allowed on that mount, without re-encrypting anything. When a user is removed from the mount, access is cut on the next request; full cryptographic revocation is an explicit admin action.

**Why this priority**: Sharing is the reason keys are per user instead of per mount; without it a per-user key adds cost and no benefit.

**Independent Test**: Two users on the same encrypted mount; user A downloads, user B plays. Remove B; B can no longer play. Rotate the mount's key; A keeps access and the on-disk ciphertext changes only as part of the rotation job.

**Acceptance Scenarios**:

1. **Given** users A and B allowed on an encrypted mount, **When** A downloads an item, **Then** B can browse and play it, and no file content is rewritten to grant B access.
2. **Given** the same mount, **When** B is removed from the allowed list, **Then** B's next request is refused even though the stored ciphertext still exists.
3. **Given** a mount with per-user subdirectories, **When** user A accesses it, **Then** A sees only A's encrypted subtree and cannot reach another user's files.
4. **Given** an administrator triggers a full key rotation for the mount, **When** it completes, **Then** the old key material can no longer open new files and allowed users keep access.

---

### User Story 4 - Migrating an existing library (Priority: P4)

An administrator enables encryption on a mount that already holds a large plaintext library. A resumable job encrypts it without downtime and without ever leaving a half-written file that looks complete.

**Why this priority**: Real installations are not empty; without migration the feature only applies to greenfield mounts.

**Independent Test**: Start the migration on a library of mixed sizes, kill the process repeatedly at random points, restart: no corrupt files, no data loss, migration resumes and finishes; interrupted files remain playable.

**Acceptance Scenarios**:

1. **Given** a plaintext library on a mount, **When** the admin starts the migration, **Then** it runs in the background, reports progress, and can be paused and resumed.
2. **Given** the migration is interrupted (crash, restart, cancellation), **When** the service comes back, **Then** no file is corrupt or truncated at its final name, and the job resumes where it stopped.
3. **Given** a file is being migrated while a user plays it, **When** the migration reaches that file, **Then** playback is not broken and the user is not served partial data.
4. **Given** the migration is complete, **When** the volume is inspected directly, **Then** no plaintext content or readable names remain for migrated files.

---

### User Story 5 - Recovery without the application (Priority: P5)

An operator needs the data even if JackUI does not run (server rebuild, disaster recovery, audit). A documented, auditable path decrypts an exported library on another machine.

**Why this priority**: Making the application the only way to read data is an unacceptable lock-in for a home library; it is late in priority only because it is exercised rarely.

**Independent Test**: Export an encrypted library plus the required key material, decrypt it on a machine without JackUI, and compare the result byte-for-byte with the originals.

**Acceptance Scenarios**:

1. **Given** the documented recovery inputs, **When** an operator follows the procedure, **Then** the original files are recovered byte-identical, including names.
2. **Given** a key is missing or wrong, **When** recovery runs, **Then** it fails loudly and reports which item cannot be opened, without writing partial plaintext.
3. **Given** an administrator exports the key material, **When** it is stored according to the documentation, **Then** no key is stored in version control, logs or unencrypted backups by the product.

---

### Edge Cases

- **Master key absent or invalid at startup with encrypted mounts configured**: the application refuses to serve encrypted mounts (fail closed) and never writes plaintext to them; the error names the configuration source, not the key value.
- **Out-of-order pieces and partial writes**: a crash leaves at most incomplete pieces; no partially written piece may be reported as complete, and no plaintext may be left on the mount.
- **Disk full or I/O error mid-write**: the affected item fails visibly; no truncated file is presented as complete; retry or repair is possible.
- **File written by something else** (external modification, ciphertext replaced): integrity verification fails and the item is reported as damaged, not silently served.
- **Rename/move across encrypted and plaintext mounts**: the destination's encryption setting governs; the source is decrypted-read and re-encrypted at the destination, never copied as ciphertext into a plain mount or as plaintext into an encrypted one.
- **Names**: very long names and existing path-length limits; duplicate names differing only by case on case-insensitive volumes; non-ASCII names; names that collide after encryption.
- **Zero-byte files, empty directories, and empty torrents** must work and stay consistent.
- **Mount already encrypted at the volume layer** (e.g. rclone crypt): not encrypted twice; the per-mount option stays off there.
- **User removed or disabled while streaming**: the next request is refused; in-flight playback ends at the current session boundary.
- **Key rotation or recipient change during an active download**: the in-progress item converges to a single consistent key; no mixed file.
- **Nodes without the key** (edge nodes): they keep relaying to the node that holds the key; they never decrypt.
- **Cache and temporary artifacts**: streaming segments, thumbnails and temporary staging must never appear on the encrypted mount.
- **Case of total key loss**: the feature detects it and stops; it never silently re-encrypts over inaccessible data.

## Requirements *(mandatory)*

### Functional Requirements

**Scope and settings**

- **FR-001**: Administrators MUST be able to enable encryption per mount, from the configuration surface and from environment overrides, with the default being off.
- **FR-002**: Turning encryption on MUST apply to new writes immediately; existing plaintext content MUST remain listed and playable until migrated.
- **FR-003**: Changing or disabling the setting on a mount that already holds encrypted content MUST NOT silently make that content unreadable; the system MUST warn or refuse.

**Content and names**

- **FR-004**: All file content written to an encrypted mount MUST be unreadable without JackUI's keys.
- **FR-005**: All file and directory names written to an encrypted mount MUST be unreadable on the volume, and the mapping MUST be stable: the same name in different directories must produce different on-disk names.
- **FR-006**: Directory structure and file sizes MAY remain visible (accepted metadata leak).
- **FR-007**: Moving or renaming a directory inside an encrypted mount MUST NOT rewrite the names of its descendants.
- **FR-008**: Files MUST remain self-describing: moving or renaming a file keeps it readable, independent of database state.
- **FR-009**: The format MUST be versioned and MUST reject unknown versions instead of misinterpreting data.

**No plaintext on the volume**

- **FR-010**: No plaintext, and no plaintext name, MAY ever be written to an encrypted mount, including during an unfinished download.
- **FR-011**: Data that arrives in arbitrary order MUST be encrypted as it is written; a partially downloaded file MUST be decryptable for the parts that are complete.
- **FR-012**: Temporary artifacts (streaming segments, thumbnails, staging files, index copies) MUST NOT be placed on an encrypted mount.

**Keys and access**

- **FR-013**: Each user MUST have an encryption identity protected by a master key supplied through environment configuration.
- **FR-014**: Login by password, login by external provider, and an administrator password reset MUST NOT lose access to encrypted content.
- **FR-015**: Users allowed on a mount MUST access all content of that mount; users not allowed MUST be refused, evaluated per request.
- **FR-016**: Granting a user access MUST NOT rewrite file content.
- **FR-017**: Removing a user MUST take effect on access checks immediately; cryptographic revocation MUST be an explicit, separate admin action with progress and completion reporting.
- **FR-018**: The system MUST detect a missing, wrong or malformed master key at startup when at least one encrypted mount is configured, and MUST fail closed for those mounts.
- **FR-019**: Key material MUST never be written to logs, listings, API responses or version control.

**Parity**

- **FR-020**: Playback, including streaming before completion, seeking, transcoding, and all playback variants, MUST work for encrypted files.
- **FR-021**: Thumbnails, subtitle extraction (embedded and sidecar), archive preview, text viewing and editing, and metadata reading MUST work for encrypted files.
- **FR-022**: Integrity verification, seeding after completion, boot-time reconciliation and resumption of unfinished downloads MUST work for encrypted files, without re-downloading verified pieces.
- **FR-023**: Duplicate detection MUST compare real content, including across encrypted and plaintext mounts.
- **FR-024**: Rename, move, promote, upload and delete MUST respect the destination mount's encryption setting; cross-setting moves MUST transcode content, never copy raw bytes.
- **FR-025**: Per-user subdirectory isolation MUST apply to encrypted mounts exactly as to plaintext mounts.
- **FR-026**: Free-space accounting and listing must remain correct and MUST reflect real on-disk size, including overhead.

**Interoperability boundaries**

- **FR-027**: External import automation (*arr / Transmission-style clients) MUST refuse to import from an encrypted mount with an explicit error.
- **FR-028**: A mount already encrypted at the volume layer MUST be able to stay unencrypted at the application layer; the two are complementary and never combined silently.
- **FR-029**: Nodes that do not hold the keys MUST keep relaying traffic and MUST NOT decrypt.

**Migration and recovery**

- **FR-030**: An administrator MUST be able to start, pause, resume, and monitor a background migration of an existing plaintext library on a mount.
- **FR-031**: The migration MUST be crash-safe and idempotent: no destination file may appear complete before its content is durable, and the source may be removed only after verification.
- **FR-032**: Migration MUST not break playback of the file being migrated.
- **FR-033**: An operator MUST be able to recover the library without a running JackUI, using documented inputs; the result MUST be byte-identical, names included.
- **FR-034**: Recovery MUST fail loudly on a wrong or missing key and MUST NOT write partial plaintext.

**Damage and failure**

- **FR-035**: Corrupted or externally modified ciphertext MUST be reported as damage, never served as valid content.
- **FR-036**: On any failure, the system MUST prefer refusing the operation over silently falling back to plaintext storage.

### Key Entities *(include if feature involves data)*

- **Mount encryption setting**: per mount; on/off, format version in use, and the scope whose key protects its content.
- **User encryption identity**: per user; the material that lets JackUI open content shared with that user, protected by the master key; survives password reset and external-provider login.
- **Scope key**: the key that protects one mount, or one user's subtree on a per-user mount; wrapped for each allowed user.
- **Protected file header**: per file; self-describing metadata (format version, file identity) that lets the file be opened after a move or rename, independent of the database.
- **Migration job**: per mount; state (idle, running, paused, completed, failed), progress, per-file outcome, resumable across restarts.
- **Recipient grant**: per (scope, user); presence means the user can open that scope; grants are added and removed without touching file content.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: For a sample encrypted mount covering zero-byte files, small files, multi-gigabyte files, deeply nested directories and very long names, direct inspection of the volume recovers 0 readable content bytes and 0 readable names.
- **SC-002**: The existing feature regression suite passes 100% with encryption enabled on the mount under test, with no feature disabled or marked "not supported".
- **SC-003**: Across at least 100 injected crash points during download, move and migration, 0 files are left corrupt or truncated at a final name and 0 incomplete files are reported complete.
- **SC-004**: On the ARM CI node, sequential read throughput for encrypted media is at least 70% of the plaintext baseline and playback start is no more than 1 second slower.
- **SC-005**: 100% of startup attempts with a missing, wrong or malformed master key while encrypted mounts are configured fail closed, with a clear operator-facing error and 0 plaintext bytes written.
- **SC-006**: A documented offline recovery on a machine without JackUI restores 100% of the sample library byte-identical, names included.
- **SC-007**: Granting or removing a user's access completes without rewriting file content (0 bytes of media rewritten); a full key rotation, when requested, finishes with all files openable by allowed users and unopenable by the old key.
- **SC-008**: An interrupted migration always resumes to completion with 0 corrupted files and 0 lost files.

## Assumptions

- **Legacy plaintext stays visible**: when encryption is enabled on a mount that already holds plaintext, those files remain listed and playable until migrated.
- **Migration is admin-triggered**: enabling encryption does not silently start rewriting an existing library; the admin starts the job explicitly.
- **No per-download override in this feature**: encryption is a property of the mount; forcing encryption into a plaintext mount per download is deferred.
- **Threat model**: protects against offline access to the volume (stolen disk, backup, provider, shared NAS). It does not protect against a compromised JackUI server, an administrator holding the master key, or an authorized user who re-downloads the content.
- **Accepted metadata leak**: directory structure, file sizes and timestamps remain visible; names and content do not.
- **Local cache stays plaintext**: the streaming cache (segments, thumbnails) and temporary staging are local, non-shared, and out of scope for encryption.
- **Volume-level encryption is complementary**: rclone crypt, gocryptfs and similar are not replaced and are not combined with this feature on the same mount.
- **No interop with third-party crypt formats** in this feature; the format is JackUI's own.
- **Keys live on the server**: users do not manage passphrases; an external-provider user with no password must still have access.
- **Edge and other nodes** keep relaying to the node that holds the keys; key distribution to nodes is out of scope.
- **External automation (*arr)** keeps working for plaintext mounts only; encryption and automatic import are mutually exclusive by design.
