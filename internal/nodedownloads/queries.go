package nodedownloads

// Query constants: every statement is a compile-time constant (column lists
// are constants too) and every value is a bind parameter.
const (
	qClaimJob = `UPDATE node_downloads
	 SET state = 'active', claim_instance = $2, claim_epoch = $3, fencing_token = fencing_token + 1, updated_at = clock_timestamp()
	 WHERE id = (SELECT id FROM node_downloads
	  WHERE node_id = $1 AND (state = 'queued' OR (state = 'active' AND claim_epoch < $3))
	  ORDER BY created_at, id LIMIT 1 FOR UPDATE SKIP LOCKED)
	 RETURNING ` + jobColumns
	qEnqueueJob = `INSERT INTO node_downloads (node_id, user_id, info_hash, file_index, state)
	 VALUES ($1, $2, $3, $4, 'queued') RETURNING ` + jobColumns
	qJobByID       = `SELECT ` + jobColumns + ` FROM node_downloads WHERE id = $1`
	qJobsByNode    = `SELECT ` + jobColumns + ` FROM node_downloads WHERE node_id = $1 ORDER BY created_at, id`
	qTransitionJob = `UPDATE node_downloads SET state = $5, updated_at = clock_timestamp()
	 WHERE id = $1 AND node_id = $2 AND claim_instance = $3 AND claim_epoch = $4 AND state = 'active'
	 RETURNING ` + jobColumns
)
