package io.github.lgldsilva.jackui.tv.platform

import android.net.Uri
import androidx.annotation.OptIn
import androidx.media3.common.PlaybackException
import androidx.media3.common.util.UnstableApi
import androidx.media3.datasource.DataSchemeDataSource
import androidx.media3.datasource.DataSource
import androidx.media3.datasource.DataSourceException
import androidx.media3.datasource.DataSpec
import androidx.media3.datasource.TransferListener

/**
 * The player's only data source: `data:` URIs (subtitles the app already
 * fetched) and http(s) through [http]. Unlike `DefaultDataSource`, a URI from
 * a server playlist can never reach `file:`, `content:`, `asset:` or UDP.
 */
@OptIn(UnstableApi::class)
class DataOrHttpDataSource(
    private val http: DataSource,
) : DataSource {
    private val data = DataSchemeDataSource()
    private var current: DataSource? = null

    override fun addTransferListener(transferListener: TransferListener) {
        http.addTransferListener(transferListener)
        data.addTransferListener(transferListener)
    }

    override fun open(dataSpec: DataSpec): Long {
        val source =
            when (dataSpec.uri.scheme?.lowercase()) {
                "data" -> data
                "http", "https" -> http
                else -> throw DataSourceException(PlaybackException.ERROR_CODE_IO_NETWORK_CONNECTION_FAILED)
            }
        current = source
        return source.open(dataSpec)
    }

    override fun read(
        buffer: ByteArray,
        offset: Int,
        length: Int,
    ): Int = checkNotNull(current) { "not opened" }.read(buffer, offset, length)

    override fun getUri(): Uri? = current?.uri

    override fun getResponseHeaders(): Map<String, List<String>> = current?.responseHeaders ?: emptyMap()

    override fun close() {
        try {
            current?.close()
        } finally {
            current = null
        }
    }

    class Factory(
        private val http: DataSource.Factory,
    ) : DataSource.Factory {
        override fun createDataSource(): DataSource = DataOrHttpDataSource(http.createDataSource())
    }
}
