package io.github.lgldsilva.jackui.tv.core.watchnext

import kotlin.test.Test
import kotlin.test.assertEquals

class WatchNextPlannerTest {
    private fun item(
        key: String,
        at: Long,
        pos: Long = 1_000,
    ) = WatchNextItem(key, "T-$key", 0, pos, 10_000, at, "jackui://play?h=$key")

    @Test
    fun `wanted keeps one row per key, newest engagement first, bounded`() {
        val items = listOf(item("a", 1), item("b", 5), item("a", 9, pos = 2_000), item("c", 5))
        assertEquals(listOf("a", "b", "c"), WatchNextPlanner.wanted(items).map { it.key })
        assertEquals(2_000, WatchNextPlanner.wanted(items).first().positionMs)
        assertEquals(listOf("a", "b"), WatchNextPlanner.wanted(items, limit = 2).map { it.key })
        val many = (1..30).map { item("k$it", it.toLong()) }
        assertEquals(WatchNextPlanner.LIMIT, WatchNextPlanner.wanted(many).size)
        assertEquals("k30", WatchNextPlanner.wanted(many).first().key)
    }

    @Test
    fun `inserts new rows, updates changed ones, leaves equal ones alone`() {
        val published = listOf(PublishedProgram(1, item("a", 1)), PublishedProgram(2, item("b", 2)))
        val ops = WatchNextPlanner.plan(listOf(item("a", 1), item("b", 3), item("c", 4)), published)
        // newest first: c (4) is inserted before b (3) is updated
        assertEquals(listOf(WatchNextOp.Insert(item("c", 4)), WatchNextOp.Update(2, item("b", 3))), ops)
    }

    @Test
    fun `deletes rows no longer wanted and duplicate rows of a key`() {
        val published =
            listOf(
                PublishedProgram(5, item("a", 1)),
                PublishedProgram(3, item("a", 1)),
                PublishedProgram(4, item("gone", 1)),
            )
        val ops = WatchNextPlanner.plan(listOf(item("a", 1)), published)
        assertEquals(listOf(WatchNextOp.Delete(5), WatchNextOp.Delete(4)), ops)
        assertEquals(
            listOf(WatchNextOp.Delete(3), WatchNextOp.Delete(5), WatchNextOp.Delete(4)),
            WatchNextPlanner.plan(emptyList(), published),
        )
    }

    @Test
    fun `a row read back without its file index is not rewritten`() {
        val readBack = item("a", 1).copy(fileIndex = null)
        assertEquals(emptyList(), WatchNextPlanner.plan(listOf(item("a", 1)), listOf(PublishedProgram(1, readBack))))
        val moved = item("a", 1).copy(link = "jackui://play?h=a&f=9")
        assertEquals(listOf(WatchNextOp.Update(1, moved)), WatchNextPlanner.plan(listOf(moved), listOf(PublishedProgram(1, readBack))))
    }

    @Test
    fun `rows pushed out by the limit are deleted`() {
        val published = (1..3).map { PublishedProgram(it.toLong(), item("k$it", it.toLong())) }
        val ops = WatchNextPlanner.plan(published.map { it.item }, published, limit = 2)
        assertEquals(listOf(WatchNextOp.Delete(1)), ops)
    }
}
