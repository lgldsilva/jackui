package io.github.lgldsilva.jackui.tv.core.watchnext

/**
 * Pure diff between what the launcher should show and what it shows: the
 * newest [LIMIT] titles (by last engagement), one row per [WatchNextItem.key];
 * duplicate published rows and rows no longer wanted are deleted, changed rows
 * updated, new ones inserted. Unchanged rows produce no operation.
 */
object WatchNextPlanner {
    const val LIMIT = 16

    /** Wanted rows: one per key (the most recent engagement wins), newest first, at most [limit]. */
    fun wanted(
        items: List<WatchNextItem>,
        limit: Int = LIMIT,
    ): List<WatchNextItem> =
        items
            .groupBy { it.key }
            .map { (_, same) -> same.maxBy { it.lastEngagementMs } }
            .sortedWith(compareByDescending<WatchNextItem> { it.lastEngagementMs }.thenBy { it.key })
            .take(limit)

    fun plan(
        desired: List<WatchNextItem>,
        published: List<PublishedProgram>,
        limit: Int = LIMIT,
    ): List<WatchNextOp> {
        val wanted = wanted(desired, limit)
        val wantedKeys = wanted.map { it.key }.toSet()
        // Oldest id first: the row the launcher has had longest is the one kept.
        val byKey = published.sortedBy { it.id }.groupBy { it.item.key }
        val ops = mutableListOf<WatchNextOp>()
        byKey.forEach { (key, rows) ->
            val extra = if (key in wantedKeys) rows.drop(1) else rows
            extra.forEach { ops += WatchNextOp.Delete(it.id) }
        }
        wanted.forEach { item ->
            val row = byKey[item.key]?.first()
            when {
                row == null -> ops += WatchNextOp.Insert(item)
                !row.item.samePublished(item) -> ops += WatchNextOp.Update(row.id, item)
            }
        }
        return ops
    }
}
