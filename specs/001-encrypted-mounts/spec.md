# Feature Specification: Encrypted Mounts

**Feature Branch**: `001-encrypted-mounts`

**Created**: 2026-12-08

**Status**: Draft

**Input**: User description: "Deixar o arquivo de download encriptado com uma chave do usuário, compartilhável entre usuários, para que quem acessa o volume diretamente fora do JackUI não consiga ler." Decisions taken in review: encryption covers content and file/directory names; no plaintext on the encrypted volume at any moment (including during download); keys are per user and held by the server under a master key from environment configuration; sharing is explicit per item with read-and-edit rights; volume-level encryption tools are complementary, not replaced.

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

### User Story 3 - Sharing an encrypted item with another user (Priority: P3)

A user grants another user access to a specific file or folder in an encrypted mount. The recipient finds it under "shared with me", can play it and edit it (metadata, subtitles, organizing inside the granted folder), and the owner can revoke at any time. On mounts with per-user subdirectories this is the only way to cross user boundaries; isolation stays the default on every other path.

**Why this priority**: Keys are per user; sharing is what makes per-user keys worth their cost. Explicit shares keep per-user isolation meaningful instead of turning it into decoration.

**Independent Test**: Two users on a per-user-subpath encrypted mount; A shares a folder with B; B sees it only under "shared with me", plays a file and renames one inside the grant; A revokes; B is refused on the next request, and no media byte was rewritten.

**Acceptance Scenarios**:

1. **Given** users A and B allowed on the same encrypted mount, **When** A shares an item or folder with B, **Then** B sees it under "shared with me", can play it and can edit metadata, subtitles and organization inside the grant, with no file content rewritten.
2. **Given** the same grant, **When** B tries to delete the item or re-share it with someone else, **Then** the system refuses (owner-only actions).
3. **Given** A revokes the grant, **When** B requests the item, **Then** access is refused on that request.
4. **Given** a third user C without a grant, **When** C requests the item, **Then** access is refused.
5. **Given** the administrator rotates the mount key, **When** it completes, **Then** recipients keep access and the old key opens nothing new.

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
- **Writes smaller than one protected unit** (sidecars, uploads, metadata): must not corrupt or balloon the file; the unit is completed before it is sealed.
- **Disk full or I/O error mid-write**: the affected item fails visibly; no truncated file is presented as complete; retry or repair is possible.
- **File written by something else** (external modification, ciphertext replaced): integrity verification fails and the item is reported as damaged, not silently served.
- **Rename/move across encrypted and plaintext mounts**: the destination's encryption setting governs; the source is decrypted-read and re-encrypted at the destination, never copied as ciphertext into a plain mount or as plaintext into an encrypted one. Moving between two encrypted mounts does not rewrite content.
- **Names**: very long names, names differing only by case on case-insensitive volumes, non-ASCII names, and collisions after name protection.
- **Zero-byte files, empty directories, and empty torrents** must work and stay consistent.
- **Mount already encrypted at the volume layer** (e.g. rclone crypt): not encrypted twice; the per-mount option stays off there.
- **User removed or disabled while streaming**: the next request is refused; in-flight playback ends at the current session boundary.
- **Key rotation or recipient change during an active download**: the in-progress item converges to a single consistent key; no mixed file.
- **Nodes without the key** (edge nodes): they keep relaying to the node that holds the key; they never decrypt.
- **Cache and temporary artifacts**: streaming segments, thumbnails and temporary staging must never appear on the encrypted mount.
- **Share target renamed or moved inside the mount**: the grant follows the item.
- **Share target moved to another mount**: the grant becomes invalid instead of leaking access.
- **Share to a user who loses access to the mount**: both layers refuse.
- **Two recipients editing the same file**: a stale write is rejected, never silently overwriting the other edit.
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
- **FR-015**: Users allowed on a mount MUST access that mount's own scope; on mounts with per-user subdirectories, content inside another user's subtree MUST require an explicit share.
- **FR-016**: Granting a user access MUST NOT rewrite file content.
- **FR-017**: Removing a user, or revoking a share, MUST take effect on access checks immediately; cryptographic revocation MUST be an explicit, separate admin action with progress and completion reporting.
- **FR-018**: The system MUST detect a missing, wrong or malformed master key at startup when at least one encrypted mount is configured, and MUST fail closed for those mounts.
- **FR-019**: Key material MUST never be written to logs, listings, API responses or version control.

**Sharing**

- **FR-020**: An owner MUST be able to share a file or a folder subtree with another user; recipients MUST see grants under a dedicated listing and MUST be able to read and play.
- **FR-021**: A share MUST grant editing inside the granted scope (metadata, subtitles, organization) without rewriting media content.
- **FR-022**: Deletion and re-sharing of a shared item MUST remain owner-only.
- **FR-023**: A grant MUST follow the item across renames and moves inside the mount, and MUST become invalid when the item leaves the mount.
- **FR-024**: Concurrent edits MUST use optimistic concurrency: a stale write MUST be rejected, never silently overwrite a newer one.

**Parity**

- **FR-025**: Playback, including streaming before completion, seeking, transcoding, and all playback variants, MUST work for encrypted files.
- **FR-026**: Thumbnails, subtitle extraction (embedded and sidecar), archive preview, text viewing and editing, and metadata reading MUST work for encrypted files.
- **FR-027**: Integrity verification, seeding after completion, boot-time reconciliation and resumption of unfinished downloads MUST work for encrypted files, without re-downloading verified pieces.
- **FR-028**: Duplicate detection MUST compare real content, including across encrypted and plaintext mounts.
- **FR-029**: Rename, move, promote, upload and delete MUST respect the destination mount's encryption setting; cross-setting moves MUST transcode content, never copy raw bytes.
- **FR-030**: Per-user subdirectory isolation MUST apply to encrypted mounts exactly as to plaintext mounts, except where an explicit share grants access.
- **FR-031**: Free-space accounting and listing must remain correct and MUST reflect real on-disk size, including overhead.

**Interoperability boundaries**

- **FR-032**: External import automation (*arr / Transmission-style clients) MUST refuse to import from an encrypted mount with an explicit error.
- **FR-033**: A mount already encrypted at the volume layer MUST be able to stay unencrypted at the application layer; the two are complementary and never combined silently.
- **FR-034**: Nodes that do not hold the keys MUST keep relaying traffic and MUST NOT decrypt.

**Migration and recovery**

- **FR-035**: An administrator MUST be able to start, pause, resume, and monitor a background migration of an existing plaintext library on a mount.
- **FR-036**: The migration MUST be crash-safe and idempotent: no destination file may appear complete before its content is durable, and the source may be removed only after verification.
- **FR-037**: Migration MUST not break playback of the file being migrated.
- **FR-038**: An operator MUST be able to recover the library without a running JackUI, using documented inputs; the result MUST be byte-identical, names included.
- **FR-039**: Recovery MUST fail loudly on a wrong or missing key and MUST NOT write partial plaintext.

**Damage and failure**

- **FR-040**: Corrupted or externally modified ciphertext MUST be reported as damage, never served as valid content.
- **FR-041**: On any failure, the system MUST prefer refusing the operation over silently falling back to plaintext storage.

### Key Entities *(include if feature involves data)*

- **Mount encryption setting**: per mount; on/off, format version in use, and the scope whose key protects its content.
- **User encryption identity**: per user; the material that lets JackUI open content shared with that user, protected by the master key; survives password reset and external-provider login.
- **Scope key**: the key that protects one mount; wrapped for each user who may open its content.
- **Protected file header**: per file; self-describing metadata (format version, file identity, protected key material) that lets the file be opened after a move or rename, independent of the database.
- **Item share**: per (owner, item or folder subtree, recipient); read-and-edit rights; revocable by the owner; follows the item inside the mount.
- **Recipient grant**: the cryptographic counterpart of a mount allowance or an item share; presence means that user can open the scope's content.
- **Migration job**: per mount; state (idle, running, paused, completed, failed), progress, per-file outcome, resumable across restarts.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: For a sample encrypted mount covering zero-byte files, small files, multi-gigabyte files, deeply nested directories and very long names, direct inspection of the volume recovers 0 readable content bytes and 0 readable names.
- **SC-002**: The existing feature regression suite passes 100% with encryption enabled on the mount under test, with no feature disabled or marked "not supported".
- **SC-003**: Across at least 100 injected crash points during download, move and migration, 0 files are left corrupt or truncated at a final name and 0 incomplete files are reported complete.
- **SC-004**: On the ARM CI node, sequential read throughput for encrypted media is at least 70% of the plaintext baseline and playback start is no more than 1 second slower.
- **SC-005**: 100% of startup attempts with a missing, wrong or malformed master key while encrypted mounts are configured fail closed, with a clear operator-facing error and 0 plaintext bytes written.
- **SC-006**: A documented offline recovery on a machine without JackUI restores 100% of the sample library byte-identical, names included.
- **SC-007**: Granting or revoking access completes without rewriting file content (0 bytes of media rewritten); a full key rotation, when requested, finishes with all files openable by allowed users and unopenable by the old key.
- **SC-008**: An interrupted migration always resumes to completion with 0 corrupted files and 0 lost files.
- **SC-009**: Sharing a folder on a per-user-subpath encrypted mount gives the recipient access to 100% of the granted subtree, and revocation takes effect on the next request, with 0 media bytes rewritten.

## Assumptions

- **Legacy plaintext stays visible** (confirmed 2026-12-08): when encryption is enabled on a mount that already holds plaintext, those files remain listed and playable until migrated.
- **Migration is admin-triggered** (confirmed 2026-12-08): enabling encryption does not silently start rewriting an existing library; the admin starts the job explicitly.
- **Cryptographic revocation is an explicit admin job** (confirmed 2026-12-08): removing a user or revoking a share cuts access immediately, but key rotation with progress/completion reporting only runs when an admin asks for it.
- **No per-download override in this feature** (confirmed 2026-12-08): encryption is a property of the mount; forcing encryption into a plaintext mount per download is deferred.
- **Sharing is explicit per item** (confirmed 2026-12-08): on per-user-subpath mounts, allowed users do not see each other's content until the owner shares it; recipients get read-and-edit rights, deletion and re-sharing stay owner-only.
- **Threat model**: protects against offline access to the volume (stolen disk, backup, provider, shared NAS). It does not protect against a compromised JackUI server, an administrator holding the master key, or an authorized user who re-downloads the content.
- **Accepted metadata leak**: directory structure, file sizes and timestamps remain visible; names and content do not.
- **Local cache stays plaintext**: the streaming cache (segments, thumbnails) and temporary staging are local, non-shared, and out of scope for encryption.
- **Volume-level encryption is complementary**: rclone crypt, gocryptfs and similar are not replaced and are not combined with this feature on the same mount.
- **No interop with third-party crypt formats** in this feature; the format is JackUI's own.
- **Keys live on the server**: users do not manage passphrases; an external-provider user with no password must still have access.
- **Edge and other nodes** keep relaying to the node that holds the keys; key distribution to nodes is out of scope.
- **External automation (*arr)** keeps working for plaintext mounts only; encryption and automatic import are mutually exclusive by design.
