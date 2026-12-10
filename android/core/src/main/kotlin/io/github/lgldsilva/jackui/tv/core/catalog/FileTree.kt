package io.github.lgldsilva.jackui.tv.core.catalog

import io.github.lgldsilva.jackui.tv.core.api.TorrentFile

/** A row of the flattened, always-expanded file tree shown on Details. */
sealed interface FileRow {
    val depth: Int

    data class Folder(
        val path: String,
        val name: String,
        override val depth: Int,
    ) : FileRow

    data class File(
        val file: TorrentFile,
        val name: String,
        override val depth: Int,
    ) : FileRow
}

/**
 * Flattens a torrent's file list into indented rows (folders before their
 * files, path order, case-insensitive). The torrent's own top folder — shared
 * by every file of a multi-file torrent — is dropped, the header already
 * shows the name. Bounded to [maxRows] so a 10 000-file pack stays usable.
 */
object FileTree {
    const val MAX_ROWS = 2000

    fun rows(
        files: List<TorrentFile>,
        maxRows: Int = MAX_ROWS,
    ): List<FileRow> {
        val sorted = files.sortedWith(compareBy(String.CASE_INSENSITIVE_ORDER) { it.path })
        val split = sorted.map { f -> f to f.path.split('/').filter { it.isNotEmpty() } }
        val dropRoot = commonRoot(split.map { it.second })
        val out = ArrayList<FileRow>()
        var open = emptyList<String>()
        for ((file, rawParts) in split) {
            if (out.size >= maxRows) break
            val parts = if (dropRoot) rawParts.drop(1) else rawParts
            val dirs = parts.dropLast(1)
            val shared = open.zip(dirs).takeWhile { (a, b) -> a == b }.size
            for (d in shared until dirs.size) {
                out += FileRow.Folder(dirs.take(d + 1).joinToString("/"), dirs[d], d)
            }
            open = dirs
            out += FileRow.File(file, parts.lastOrNull() ?: file.path, dirs.size)
        }
        return out.take(maxRows)
    }

    private fun commonRoot(paths: List<List<String>>): Boolean {
        val root = paths.firstOrNull()?.firstOrNull() ?: return false
        return paths.all { it.size > 1 && it.first() == root }
    }

    /**
     * The file "Watch" starts on: [preferred] (Continue Watching) when it
     * exists, else the server's primary file, else the first video, else the
     * first file; null for an empty torrent.
     */
    fun defaultFile(
        files: List<TorrentFile>,
        preferred: Int?,
        primary: Int,
    ): TorrentFile? =
        files.firstOrNull { it.index == preferred }
            ?: files.firstOrNull { it.index == primary }
            ?: files.firstOrNull { it.isVideo }
            ?: files.firstOrNull()
}
