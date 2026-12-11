package io.github.lgldsilva.jackui.tv.ui.player

import android.content.Context
import androidx.annotation.OptIn
import androidx.core.os.LocaleListCompat
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import androidx.media3.common.util.UnstableApi
import androidx.media3.datasource.DataSource
import androidx.media3.exoplayer.DefaultRenderersFactory
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.exoplayer.source.DefaultMediaSourceFactory
import dagger.hilt.android.lifecycle.HiltViewModel
import io.github.lgldsilva.jackui.tv.core.catalog.PlayRequest
import io.github.lgldsilva.jackui.tv.core.player.DeviceCapabilitiesProvider
import io.github.lgldsilva.jackui.tv.core.player.PlaybackResult
import io.github.lgldsilva.jackui.tv.core.player.PlayerController
import io.github.lgldsilva.jackui.tv.core.player.PlayerRepository
import io.github.lgldsilva.jackui.tv.core.player.TrackPreferences
import io.github.lgldsilva.jackui.tv.core.session.SessionManager
import io.github.lgldsilva.jackui.tv.core.watchnext.WatchNextSync
import io.github.lgldsilva.jackui.tv.di.AppScope
import io.github.lgldsilva.jackui.tv.platform.FfmpegDecoders
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.launch
import javax.inject.Inject

/**
 * Holds the [PlayerController] of the player page on screen (same pattern as
 * Details: one child scope per page, cancelled by [close]). The final progress
 * save and the lease release run on the app scope, so Back never drops them.
 */
@HiltViewModel
class PlayerViewModel
    @Inject
    constructor(
        private val repo: PlayerRepository,
        private val caps: DeviceCapabilitiesProvider,
        private val prefs: TrackPreferences,
        private val dataSource: DataSource.Factory,
        @param:AppScope private val appScope: CoroutineScope,
        private val watchNext: WatchNextSync,
        private val session: SessionManager,
    ) : ViewModel() {
        private var controller: PlayerController? = null
        private var pageScope: CoroutineScope? = null

        /** The Watch Next owner (profile) the current playback belongs to. */
        private var owner: String? = null

        fun controllerFor(request: PlayRequest): PlayerController {
            // sameFile, not ==: a request restored from saved state carries a bare magnet.
            controller?.takeIf { it.request.sameFile(request) }?.let { return it }
            controller?.let { close(it.request) }
            owner = WatchNextSync.ownerOf(session.state.value)
            val scope = CoroutineScope(viewModelScope.coroutineContext + SupervisorJob(viewModelScope.coroutineContext[Job]))
            pageScope = scope
            return PlayerController(repo, scope, appScope, request, caps, prefs, subtitleLanguages()).also {
                controller = it
                it.start()
            }
        }

        /** The page for [request] is leaving: save + release (idempotent). Null if another page replaced it. */
        fun close(request: PlayRequest): PlaybackResult? {
            val c = controller?.takeIf { it.request.sameFile(request) } ?: return null
            val result = c.close()
            // Outlives the page: the launcher's Watch Next row gets the new resume point (or loses a finished title).
            val playedBy = owner
            appScope.launch {
                watchNext.onSession(session.state.value)
                watchNext.onPlayback(playedBy, request.title, result)
            }
            pageScope?.cancel()
            pageScope = null
            controller = null
            return result
        }

        override fun onCleared() {
            controller?.close()
        }

        /** ExoPlayer wired to the authenticated data source; the ffmpeg extension (if bundled) backs up the platform decoders. */
        @OptIn(UnstableApi::class)
        fun newPlayer(context: Context): ExoPlayer {
            val mode =
                if (FfmpegDecoders.available) {
                    DefaultRenderersFactory.EXTENSION_RENDERER_MODE_ON
                } else {
                    DefaultRenderersFactory.EXTENSION_RENDERER_MODE_OFF
                }
            val renderers =
                DefaultRenderersFactory(context)
                    .setExtensionRendererMode(mode)
                    .setEnableDecoderFallback(true)
            return ExoPlayer
                .Builder(context, renderers)
                .setMediaSourceFactory(DefaultMediaSourceFactory(dataSource))
                .setSeekBackIncrementMs(SEEK_MS)
                .setSeekForwardIncrementMs(SEEK_MS)
                .build()
        }

        /** `pt-BR,pt,en` from the TV's language list (OpenSubtitles `langs`). */
        private fun subtitleLanguages(): String {
            val locales = LocaleListCompat.getAdjustedDefault()
            val tags = linkedSetOf<String>()
            for (i in 0 until locales.size()) {
                val l = locales[i] ?: continue
                if (l.country.isNotEmpty()) tags += "${l.language}-${l.country}"
                tags += l.language
            }
            return tags.take(MAX_LANGS).joinToString(",")
        }

        private companion object {
            const val SEEK_MS = 30_000L
            const val MAX_LANGS = 4
        }
    }
