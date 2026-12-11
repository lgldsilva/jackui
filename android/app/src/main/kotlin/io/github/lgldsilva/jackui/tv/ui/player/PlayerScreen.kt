package io.github.lgldsilva.jackui.tv.ui.player

import androidx.activity.compose.BackHandler
import androidx.activity.compose.LocalActivity
import androidx.compose.foundation.background
import androidx.compose.foundation.focusable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.hilt.lifecycle.viewmodel.compose.hiltViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.tv.material3.Text
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.catalog.PlayRequest
import io.github.lgldsilva.jackui.tv.core.player.PlaybackResult
import io.github.lgldsilva.jackui.tv.core.player.PlayerController
import io.github.lgldsilva.jackui.tv.core.player.PlayerState
import io.github.lgldsilva.jackui.tv.core.player.Scrubber
import io.github.lgldsilva.jackui.tv.ui.adaptive.LocalFormFactor
import io.github.lgldsilva.jackui.tv.ui.common.MessageScreen
import io.github.lgldsilva.jackui.tv.ui.common.TextButton
import io.github.lgldsilva.jackui.tv.ui.common.rememberInitialFocus
import kotlinx.coroutines.delay

/**
 * Full-screen Media3 player. The :core [PlayerController] decides what to
 * load ([io.github.lgldsilva.jackui.tv.core.player.PlaybackSession]); this
 * screen feeds ExoPlayer, the HUD and the track panels, and reports samples,
 * pauses, track lists and errors back. Back closes an open panel, otherwise
 * leaves with the final position ([onExit]); the progress save and the viewer
 * lease release outlive the screen.
 */
@Composable
fun PlayerScreen(
    request: PlayRequest,
    onExit: (PlaybackResult) -> Unit,
    /** The app went to background: where playback is (to keep a saved page's resume point current). */
    onCheckpoint: (PlaybackResult) -> Unit = {},
    vm: PlayerViewModel = hiltViewModel(),
) {
    // Keyed by file, not the whole request: a checkpoint or a restore changes its other fields.
    val file = request.infoHash.lowercase() to request.fileIndex
    val controller = remember(file) { vm.controllerFor(request) }
    val state by controller.state.collectAsStateWithLifecycle()
    val context = LocalContext.current
    val player = remember(file) { vm.newPlayer(context) }
    val view = remember(file) { PlayerViewState() }
    val exit = {
        // Ended + Back (or a double Back) must pop the page once.
        if (!view.exited) {
            view.exited = true
            player.pause()
            player.reportTo(controller, playing = false)
            onExit(vm.close(request) ?: controller.close())
        }
    }
    val activity = LocalActivity.current
    // Declared before PlayerBindings so it is disposed AFTER it: the MediaSession is released before the player.
    DisposableEffect(file) {
        onDispose {
            if (activity?.isChangingConfigurations == true) {
                // The ViewModel (and the controller) survive: the next player resumes where this one is.
                player.reportTo(controller, playing = false)
                controller.resync()
            } else {
                player.reportTo(controller, playing = false)
                vm.close(request)
            }
            player.release()
        }
    }
    val checkpoint by rememberUpdatedState(onCheckpoint)
    PlayerBindings(player, controller, view, onEnded = exit, onBackground = { checkpoint(controller.snapshot()) })
    BackHandler {
        if (view.panel != null) view.panel = null else exit()
    }
    val rootFocus = remember { FocusRequester() }
    val playFocus = remember { FocusRequester() }
    val scrubber = remember(file) { Scrubber() }
    val currentExit by rememberUpdatedState(exit)
    // Remembered: it tracks which KeyDowns it consumed across recompositions.
    val keys = remember(file) { PlayerKeyHandler(player, view, scrubber, onExit = { currentExit() }) }
    val touch = LocalFormFactor.current.touch
    if (touch) HandheldPlayback()
    val gestures =
        if (touch) {
            Modifier.playerTouchGestures(view) { delta -> player.seekTo((player.currentPosition + delta).coerceAtLeast(0)) }
        } else {
            Modifier
        }
    Box(
        Modifier
            .fillMaxSize()
            .background(Color.Black)
            .then(gestures)
            .focusRequester(rootFocus)
            .onPreviewKeyEvent { keys.handle(it, interactive = state is PlayerState.Active) }
            .focusable(),
    ) {
        VideoSurface(player, view.playing)
        when (val s = state) {
            PlayerState.Preparing -> {
                Text(stringResource(R.string.player_preparing), Modifier.align(Alignment.Center), color = Color.White)
            }

            is PlayerState.Failed -> {
                FailedOverlay(s, controller::retry, exit)
            }

            is PlayerState.Active -> {
                ActiveOverlays(request, s, player, controller, view, playFocus, onExit = exit)
            }
        }
    }
    HudFocus(view, rootFocus, if (touch) rootFocus else playFocus, state)
}

/**
 * Moves focus: HUD shown → its Play button; HUD and panels hidden → the root
 * (D-pad = scrub). Touch layouts pass the root as [playFocus]: no button lights
 * up under the finger, and a keyboard's media keys still reach the root.
 */
@Composable
private fun HudFocus(
    view: PlayerViewState,
    rootFocus: FocusRequester,
    playFocus: FocusRequester,
    state: PlayerState,
) {
    LaunchedEffect(view.hudVisible, view.panel, state is PlayerState.Active) {
        if (state !is PlayerState.Active) return@LaunchedEffect
        val target =
            if (view.hudVisible && view.panel == null) {
                playFocus
            } else if (view.panel == null) {
                rootFocus
            } else {
                null
            }
        target?.let { runCatching { it.requestFocus() } }
    }
    // Auto-hide while playing; any key (PlayerKeyHandler) bumps [PlayerViewState.interaction].
    LaunchedEffect(view.hudVisible, view.interaction, view.playing, view.panel) {
        if (view.hudVisible && view.playing && view.panel == null) {
            delay(HUD_TIMEOUT_MS)
            view.hudVisible = false
        }
    }
}

@Composable
private fun FailedOverlay(
    state: PlayerState.Failed,
    onRetry: () -> Unit,
    onBack: () -> Unit,
) {
    val focus = rememberInitialFocus(state)
    MessageScreen(stringResource(R.string.player_failed, playerErrorText(state.error))) {
        TextButton(stringResource(R.string.retry), onRetry, Modifier.focusRequester(focus))
        TextButton(stringResource(R.string.player_exit), onBack)
    }
}

/** Mutable UI state shared by the bindings, the key handler and the overlays. */
class PlayerViewState {
    var hudVisible by mutableStateOf(true)
    var panel by mutableStateOf<Panel?>(null)
    var playing by mutableStateOf(false)
    var buffering by mutableStateOf(false)
    var positionMs by mutableStateOf(0L)
    var durationMs by mutableStateOf(0L)
    var scrubTargetMs by mutableStateOf<Long?>(null)
    var interaction by mutableIntStateOf(0)
    var exited = false

    fun poke() {
        hudVisible = true
        interaction++
    }
}

private const val HUD_TIMEOUT_MS = 5_000L
