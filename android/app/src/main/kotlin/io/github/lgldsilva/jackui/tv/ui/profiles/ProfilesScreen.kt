package io.github.lgldsilva.jackui.tv.ui.profiles

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.focusGroup
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.dp
import androidx.hilt.lifecycle.viewmodel.compose.hiltViewModel
import androidx.lifecycle.ViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewModelScope
import dagger.hilt.android.lifecycle.HiltViewModel
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.session.ProfileAction
import io.github.lgldsilva.jackui.tv.core.session.ProfileChoice
import io.github.lgldsilva.jackui.tv.core.session.ProfilePicker
import io.github.lgldsilva.jackui.tv.core.session.ProfilePickerState
import io.github.lgldsilva.jackui.tv.core.session.SessionManager
import io.github.lgldsilva.jackui.tv.ui.common.Actions
import io.github.lgldsilva.jackui.tv.ui.common.Body
import io.github.lgldsilva.jackui.tv.ui.common.ErrorLine
import io.github.lgldsilva.jackui.tv.ui.common.ScreenColumn
import io.github.lgldsilva.jackui.tv.ui.common.TextButton
import io.github.lgldsilva.jackui.tv.ui.common.Title
import io.github.lgldsilva.jackui.tv.ui.common.errorText
import io.github.lgldsilva.jackui.tv.ui.common.rememberInitialFocus
import kotlinx.coroutines.flow.StateFlow
import javax.inject.Inject

@HiltViewModel
class ProfilesViewModel
    @Inject
    constructor(
        session: SessionManager,
    ) : ViewModel() {
        private val picker = ProfilePicker(session, viewModelScope)
        val state: StateFlow<ProfilePickerState> = picker.state

        fun load() = picker.load()
    }

/**
 * Profile picker (`GET /api/auth/device/profiles`): the profiles paired on
 * this TV, current first. Picking a stored one switches to it (its PIN is
 * asked if set); one not stored here — or "Add a profile" — pairs it. Back
 * closes the picker.
 */
@Composable
fun ProfilesScreen(
    onPick: (ProfileAction) -> Unit,
    onClose: () -> Unit,
    vm: ProfilesViewModel = hiltViewModel(),
) {
    val state by vm.state.collectAsStateWithLifecycle()
    // Until this opening's load has started, show Loading: a reopened picker never flashes the previous list.
    var started by remember { mutableStateOf(false) }
    LaunchedEffect(Unit) {
        vm.load()
        started = true
    }
    ProfilesContent(if (started) state else ProfilePickerState.Loading, onPick, onRetry = vm::load, onClose = onClose)
}

/** Stateless picker. Focus starts on the first row (the current profile), or on the first action without rows. */
@Composable
internal fun ProfilesContent(
    state: ProfilePickerState,
    onPick: (ProfileAction) -> Unit,
    onRetry: () -> Unit,
    onClose: () -> Unit,
) {
    BackHandler(onBack = onClose)
    val focus = rememberInitialFocus(state::class)
    ScreenColumn {
        Title(stringResource(R.string.profiles_title))
        val choices = (state as? ProfilePickerState.Loaded)?.directory?.choices.orEmpty()
        when (state) {
            ProfilePickerState.Loading -> {
                Body(stringResource(R.string.loading))
            }

            is ProfilePickerState.Failed -> {
                ErrorLine(stringResource(R.string.error_local))
            }

            is ProfilePickerState.Loaded -> {
                state.directory.error?.let {
                    ErrorLine(
                        stringResource(R.string.profiles_local_only, errorText(it)),
                    )
                }
            }
        }
        Column(Modifier.focusGroup(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            choices.forEachIndexed { i, choice ->
                TextButton(label(choice), { onPick(ProfileAction.of(choice)) }, if (i == 0) Modifier.focusRequester(focus) else Modifier)
            }
        }
        Actions {
            val first = if (choices.isEmpty()) Modifier.focusRequester(focus) else Modifier
            if (state is ProfilePickerState.Failed) {
                TextButton(stringResource(R.string.retry), onRetry, first)
            } else {
                TextButton(stringResource(R.string.profiles_add), { onPick(ProfileAction.Pair) }, first)
            }
            TextButton(stringResource(R.string.profiles_back), onClose)
        }
    }
}

@Composable
private fun label(c: ProfileChoice): String =
    when {
        c.current -> stringResource(R.string.profiles_current, c.username)
        !c.onThisTv -> stringResource(R.string.profiles_pair, c.username)
        c.hasPin == true -> stringResource(R.string.profiles_pin, c.username)
        else -> c.username
    }
