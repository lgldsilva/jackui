package io.github.lgldsilva.jackui.tv.ui.player

import androidx.annotation.OptIn
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.ui.Modifier
import androidx.compose.ui.input.key.KeyEvent
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.nativeKeyCode
import androidx.compose.ui.input.key.type
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.viewinterop.AndroidView
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.media3.common.PlaybackException
import androidx.media3.common.Player
import androidx.media3.common.Tracks
import androidx.media3.common.util.UnstableApi
import androidx.media3.common.util.Util
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.session.MediaSession
import androidx.media3.ui.AspectRatioFrameLayout
import androidx.media3.ui.PlayerView
import io.github.lgldsilva.jackui.tv.core.player.PlayerCommand
import io.github.lgldsilva.jackui.tv.core.player.PlayerController
import io.github.lgldsilva.jackui.tv.core.player.PlayerState
import io.github.lgldsilva.jackui.tv.core.player.RemoteKeys
import io.github.lgldsilva.jackui.tv.core.player.Scrubber
import kotlinx.coroutines.delay

/**
 * Wires ExoPlayer to the controller: (re)loads every new session generation,
 * applies native audio / side-loaded text selections, reports progress
 * (~1/s), pauses, ends, track counts and errors, pauses on background, and
 * exposes a MediaSession (media keys, gamepads, Assistant transport controls).
 */
@Composable
fun PlayerBindings(
    player: ExoPlayer,
    controller: PlayerController,
    view: PlayerViewState,
    onEnded: () -> Unit,
    onBackground: () -> Unit = {},
) {
    val state by controller.state.collectAsStateWithLifecycle()
    val active = state as? PlayerState.Active
    val ended by rememberUpdatedState(onEnded)
    LaunchedEffect(active?.session?.generation) { active?.let { player.load(it.session, it.tracks.nativeTextOrdinal) } }
    LaunchedEffect(
        active?.tracks?.selectedAudio,
        active?.tracks?.nativeAudioOrdinal,
        active?.tracks?.nativeAudioByLabel,
        active?.session?.generation,
    ) {
        active?.let { player.applyAudio(it.tracks) }
    }
    LaunchedEffect(active?.tracks?.nativeTextOrdinal, active?.session?.generation) {
        active?.let { player.applyText(it.session, it.tracks) }
    }
    DisposableEffect(player, controller) {
        val listener =
            object : Player.Listener {
                override fun onIsPlayingChanged(isPlaying: Boolean) {
                    if (!isPlaying) {
                        player.reportTo(controller, playing = false)
                        controller.onPaused()
                    }
                }

                // The viewer's intent (not "is a frame moving"): buffering still shows Pause and keeps the screen on.
                override fun onPlayWhenReadyChanged(
                    playWhenReady: Boolean,
                    reason: Int,
                ) {
                    view.playing = playWhenReady
                }

                override fun onPlaybackStateChanged(playbackState: Int) {
                    view.buffering = playbackState == Player.STATE_BUFFERING
                    if (playbackState == Player.STATE_ENDED) {
                        controller.onEnded()
                        ended()
                    }
                }

                override fun onTracksChanged(tracks: Tracks) {
                    controller.onTracksAvailable(tracks.audioGroupCount())
                    val current = controller.state.value as? PlayerState.Active ?: return
                    player.applyAudio(current.tracks)
                    player.applyText(current.session, current.tracks)
                }

                override fun onPlayerError(error: PlaybackException) {
                    player.reportTo(controller, playing = false)
                    controller.onError(error.failure())
                }
            }
        player.addListener(listener)
        onDispose { player.removeListener(listener) }
    }
    ProgressTicker(player, controller, view)
    BackgroundPause(player, controller, onBackground)
    MediaSessionFor(player, controller.playbackId)
}

@Composable
private fun ProgressTicker(
    player: ExoPlayer,
    controller: PlayerController,
    view: PlayerViewState,
) {
    LaunchedEffect(player) {
        while (true) {
            view.positionMs = player.currentPosition
            view.durationMs = player.duration.coerceAtLeast(0)
            player.reportTo(controller, player.isPlaying)
            delay(TICK_MS)
        }
    }
}

/** Home button / another app on top: pause and save (resume is the viewer's call). */
@Composable
private fun BackgroundPause(
    player: ExoPlayer,
    controller: PlayerController,
    onBackground: () -> Unit,
) {
    val background by rememberUpdatedState(onBackground)
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    DisposableEffect(lifecycle, player) {
        val observer =
            LifecycleEventObserver { _, event ->
                if (event == Lifecycle.Event.ON_STOP) {
                    player.pause()
                    player.reportTo(controller, playing = false)
                    controller.onPaused()
                    background()
                }
            }
        lifecycle.addObserver(observer)
        onDispose { lifecycle.removeObserver(observer) }
    }
}

@Composable
private fun MediaSessionFor(
    player: ExoPlayer,
    id: String,
) {
    val context = LocalContext.current
    DisposableEffect(player) {
        val session = MediaSession.Builder(context, player).setId("jackui-$id").build()
        onDispose { session.release() }
    }
}

/** The video (+ side-loaded subtitles) without Media3's own controls: the Compose HUD replaces them. */
@OptIn(UnstableApi::class)
@Composable
fun VideoSurface(
    player: ExoPlayer,
    playing: Boolean,
) {
    AndroidView(
        factory = { ctx ->
            PlayerView(ctx).apply {
                useController = false
                resizeMode = AspectRatioFrameLayout.RESIZE_MODE_FIT
                this.player = player
            }
        },
        // Paused long enough, the TV's screensaver may start.
        update = {
            it.player = player
            it.keepScreenOn = playing
        },
        onRelease = { it.player = null },
        modifier = Modifier,
    )
}

/**
 * Remote / gamepad / media keys. Hidden HUD: arrows scrub (seek on release),
 * center toggles; shown HUD: the D-pad belongs to its buttons. Any key shows
 * the HUD and restarts its auto-hide timer.
 */
@OptIn(UnstableApi::class)
class PlayerKeyHandler(
    private val player: ExoPlayer,
    private val view: PlayerViewState,
    private val scrubber: Scrubber,
    private val onExit: () -> Unit,
) {
    private val consumed = mutableSetOf<Int>()

    fun handle(
        event: KeyEvent,
        interactive: Boolean,
    ): Boolean {
        val code = event.key.nativeKeyCode
        if (event.type == KeyEventType.KeyUp) return release(code)
        if (!interactive || view.panel != null) return false
        if (event.type != KeyEventType.KeyDown) return false
        // A held arrow keeps scrubbing (and accelerating) even though the first step showed the HUD.
        val scrubbing = scrubber.targetMs != null && RemoteKeys.isScrubKey(code)
        val command = RemoteKeys.command(code, hudVisible = view.hudVisible && !scrubbing)
        view.poke()
        if (command == null) return false
        consumed += code
        run(command, event.nativeKeyEvent.repeatCount)
        return true
    }

    /** The KeyUp of a key we handled is ours too: it must not click the button focus moved to meanwhile. */
    private fun release(code: Int): Boolean {
        if (!consumed.remove(code)) return false
        val target = scrubber.release() ?: return true
        view.scrubTargetMs = null
        player.seekTo(target)
        return true
    }

    private fun run(
        command: PlayerCommand,
        repeat: Int,
    ) {
        when (command) {
            PlayerCommand.TOGGLE_PLAY -> {
                Util.handlePlayPauseButtonAction(player)
            }

            PlayerCommand.PLAY -> {
                player.play()
            }

            PlayerCommand.PAUSE -> {
                player.pause()
            }

            PlayerCommand.SCRUB_BACK, PlayerCommand.SCRUB_FORWARD -> {
                view.scrubTargetMs =
                    scrubber.move(command == PlayerCommand.SCRUB_FORWARD, repeat, player.currentPosition, player.duration)
            }

            PlayerCommand.JUMP_BACK -> {
                player.seekBack()
            }

            PlayerCommand.JUMP_FORWARD -> {
                player.seekForward()
            }

            PlayerCommand.SHOW_HUD -> {
                Unit
            }

            PlayerCommand.AUDIO_PANEL -> {
                view.panel = Panel.AUDIO
            }

            PlayerCommand.SUBTITLE_PANEL -> {
                view.panel = Panel.SUBTITLES
            }

            PlayerCommand.EXIT -> {
                onExit()
            }
        }
    }
}

private const val TICK_MS = 1_000L

/** Position samples only count once a source is loaded: an empty player reports 0. */
fun Player.reportTo(
    controller: PlayerController,
    playing: Boolean,
) {
    if (currentMediaItem != null) controller.onProgress(currentPosition, duration, playing)
}
