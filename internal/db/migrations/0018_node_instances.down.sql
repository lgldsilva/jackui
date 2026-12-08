DROP TRIGGER IF EXISTS trg_node_instances_no_truncate ON node_instances;
DROP TRIGGER IF EXISTS trg_node_instances_no_delete ON node_instances;
DROP TRIGGER IF EXISTS trg_node_instances_epoch_guard ON node_instances;
DROP FUNCTION IF EXISTS node_instances_no_delete();
DROP FUNCTION IF EXISTS node_instances_epoch_guard();
DROP TABLE IF EXISTS node_instances;
