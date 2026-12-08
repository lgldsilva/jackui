package nodelease

// Query constants: every statement is a compile-time constant (column lists
// are constants too) and every value is a bind parameter.
const (
	qAcquireLease = `INSERT INTO node_instances
	 (node_id, instance_id, epoch, lease_expires_at, acquired_at, renewed_at)
	 VALUES ($1, $2, 1, clock_timestamp() + ($3 * interval '1 second'), clock_timestamp(), clock_timestamp())
	 ON CONFLICT (node_id) DO UPDATE SET instance_id = EXCLUDED.instance_id, epoch = node_instances.epoch + 1,
	  lease_expires_at = clock_timestamp() + ($3 * interval '1 second'),
	  acquired_at = clock_timestamp(), renewed_at = clock_timestamp()
	 WHERE node_instances.lease_expires_at <= clock_timestamp()
	 RETURNING ` + leaseColumns
	qRenewLease = `UPDATE node_instances
		 SET lease_expires_at = clock_timestamp() + ($2 * interval '1 second'), renewed_at = clock_timestamp()
		 WHERE node_id = $1 RETURNING ` + leaseColumns
)
