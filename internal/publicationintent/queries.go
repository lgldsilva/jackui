package publicationintent

// Query constants: every statement is a compile-time constant (column lists
// are constants too) and every value is a bind parameter.
const (
	qIntentByID          = `SELECT ` + intentColumns + ` FROM publication_intents WHERE id=$1`
	qIntentByIDForShare  = `SELECT ` + intentColumns + ` FROM publication_intents WHERE id=$1 FOR SHARE`
	qIntentByIDForUpdate = `SELECT ` + intentColumns + ` FROM publication_intents WHERE id=$1 FOR UPDATE`
	// qIntentsByOwner picks the page unfinished-first, then orders it newest
	// first (see ForOwner).
	qIntentsByOwner = `SELECT ` + intentColumns + `, ` + archivedAtOfIntent + ` FROM publication_intents
	 WHERE id IN (SELECT p.id FROM publication_intents p WHERE p.owner_id = $1
	  AND NOT EXISTS (SELECT 1 FROM unnest($3::text[]) w(id) WHERE w.id = p.id)
	  ORDER BY (p.state IN ('staged','publishing','remote_created')) DESC, p.created_at DESC, p.id DESC LIMIT $2)
	 ORDER BY created_at DESC, id DESC`
	qIntentByIDArchived = `SELECT ` + intentColumns + `, ` + archivedAtOfIntent + ` FROM publication_intents WHERE id = $1`
	// archivedAtOfIntent reads the archive mark of the publication_intents row
	// being selected (a qualified scalar subquery: no join, no ambiguous id).
	archivedAtOfIntent = `(SELECT a.archived_at FROM publication_intent_archives a
	 WHERE a.intent_id = publication_intents.id)`
	qArchivedAt           = `SELECT archived_at FROM publication_intent_archives WHERE intent_id = $1`
	qLatestObservedDigest = `SELECT ` + observedDigestColumns + ` FROM publication_observed_digests
	 WHERE intent_id=$1 AND info_hash=$2 AND file_index=$3 AND file_offset=$4 AND file_length=$5
	 ORDER BY attempt DESC LIMIT 1`
	qObservedDigestByAttempt = `SELECT ` + observedDigestColumns + ` FROM publication_observed_digests
	 WHERE intent_id=$1 AND info_hash=$2 AND file_index=$3 AND attempt=$4`
	qObservedDigestsByIntent = `SELECT ` + observedDigestColumns + ` FROM publication_observed_digests
	 WHERE intent_id=$1 ORDER BY file_index, attempt`
	qInsertIntent = `INSERT INTO publication_intents
	(id,idempotency_key,owner_id,source_node_id,source_path,asset_id,asset_version,destination_id,target_account_id,
	 content_size,content_digest_algorithm,content_digest,evidence_mode,state,revision,display_name,remote_dir,target_node_id)
	VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,'staged',1,$14,$15,NULLIF($16,''))
	ON CONFLICT DO NOTHING RETURNING ` + intentColumns
	// qCancelIntent ends the owner's pending intent; clearing the lease
	// bumps the revision every lease CAS compares, fencing the worker out.
	qCancelIntent = `UPDATE publication_intents SET state='failed', failure=$3,
	 lease_owner=NULL, lease_expires_at=NULL, lease_node_instance=NULL, lease_node_epoch=NULL,
	 revision=revision+1, updated_at=clock_timestamp()
	 WHERE id=$1 AND owner_id=$2 AND state IN ('staged','publishing') RETURNING ` + intentColumns
	// qRestageIntent stages a CANCELLED intent again while no remote
	// identity was recorded (the provider's journal still finds any object an
	// earlier attempt created, by the same operation key). Other failures are
	// terminal on purpose (a proven source mismatch). Any leftover lease is
	// cleared like Cancel does: the revision bump fences a straggler, and a
	// lease of a dead node instance would otherwise trip the node fence.
	qRestageIntent = `UPDATE publication_intents SET state='staged', failure=NULL,
	 lease_owner=NULL, lease_expires_at=NULL, lease_node_instance=NULL, lease_node_epoch=NULL,
	 revision=revision+1, updated_at=clock_timestamp()
	 WHERE id=$1 AND owner_id=$2 AND state='failed' AND failure=$3 AND remote_object_id IS NULL RETURNING ` + intentColumns
	qIntentOwner = `SELECT owner_id FROM publication_intents WHERE id=$1`
	qClaimIntent = `UPDATE publication_intents SET lease_owner=$2, lease_expires_at=clock_timestamp()+($3 * interval '1 second'),
	 lease_node_instance=$5, lease_node_epoch=$6,
	 fencing_token=fencing_token+1, revision=revision+1, updated_at=clock_timestamp()
	 WHERE id=$1 AND source_node_id=$4 AND (target_node_id IS NULL OR target_node_id=$4) AND state IN ('staged','publishing','remote_created')
	 AND (lease_expires_at IS NULL OR lease_expires_at<=clock_timestamp()) RETURNING ` + intentColumns
	setRemoteCreated = `state='remote_created', remote_account_id=$5, remote_object_id=$6, remote_version=$7,
	 remote_checksum_algorithm=COALESCE($8,remote_checksum_algorithm), remote_checksum=COALESCE($9,remote_checksum)`
	setRemoteVerified = `state='remote_verified', verification_method=$5, verification_algorithm=$6,
	 verification_digest=$7, verified_at=now()`
	leasedUpdateHead      = `UPDATE publication_intents SET `
	leasedUpdateTail      = `, revision=revision+1, updated_at=now() WHERE id=$1 AND revision=$2 AND lease_owner=$3 AND fencing_token=$4 AND lease_expires_at>clock_timestamp()`
	qLeasedPublishing     = leasedUpdateHead + `state='publishing'` + leasedUpdateTail
	qLeasedRemoteCreated  = leasedUpdateHead + setRemoteCreated + leasedUpdateTail
	qLeasedRemoteVerified = leasedUpdateHead + setRemoteVerified + leasedUpdateTail
	qLeasedFailed         = leasedUpdateHead + `state='failed', failure=$5` + leasedUpdateTail
)

// Seed-from-Drive queries (see seed.go).
const (
	// qRequestSeed asks the primary to keep seeding the owner's direct
	// publication from its Drive copy. The flag is seed metadata, not a
	// publication transition: revision and lease are left alone.
	qRequestSeed = `UPDATE publication_intents i SET seed_requested=true, seed_error=''
	 WHERE i.id=$1 AND i.owner_id=$2 AND i.source_path LIKE 'swarm/%' AND i.state <> 'failed'
	 AND EXISTS (SELECT 1 FROM publication_drive_destinations d
	   WHERE d.account_id = i.target_account_id AND d.logical_id = i.destination_id AND d.enabled AND d.seed_path <> '')
	 RETURNING ` + intentColumns
	// qStopSeed withdraws the request; the primary's reconciler then drops
	// the seed and unlinks seed_download_id.
	qStopSeed = `UPDATE publication_intents SET seed_requested=false, seed_error=''
	 WHERE id=$1 AND owner_id=$2 RETURNING ` + intentColumns
)

// Archive queries (see archive.go). The mark lives in its own table so the
// intent row (state, revision, lease, updated_at) is never written: an UPDATE
// of a row that still records a lease would run the node fence (JKN01). The
// owner's kept Drive seed row, when linked, is archived with it so the
// primary's boot seeding leaves it alone too; the user's own downloads are
// never touched (keep_seeding rows only).
const (
	qArchiveIntent = `WITH i AS (SELECT id, seed_download_id FROM publication_intents WHERE id = $1 AND owner_id = $2),
	 a AS (INSERT INTO publication_intent_archives (intent_id) SELECT id FROM i ON CONFLICT (intent_id) DO NOTHING),
	 d AS (UPDATE downloads SET archived_at = COALESCE(archived_at, now())
	   WHERE id = (SELECT seed_download_id FROM i) AND user_id = $2 AND keep_seeding)
	 SELECT id FROM i`
	qUnarchiveIntent = `WITH i AS (SELECT id, seed_download_id FROM publication_intents WHERE id = $1 AND owner_id = $2),
	 a AS (DELETE FROM publication_intent_archives WHERE intent_id IN (SELECT id FROM i)),
	 d AS (UPDATE downloads SET archived_at = NULL
	   WHERE id = (SELECT seed_download_id FROM i) AND user_id = $2 AND keep_seeding)
	 SELECT id FROM i`
)
