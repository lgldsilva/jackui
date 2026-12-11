package io.github.lgldsilva.jackui.tv.core.session

import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch

/** The session operations the profile picker needs ([SessionManager] in the app). */
interface ProfileSessions {
    suspend fun profiles(): ProfileDirectory

    suspend fun switchProfile(deviceKeyId: Long)

    suspend fun addProfile()
}

sealed interface ProfilePickerState {
    data object Loading : ProfilePickerState

    data class Loaded(
        val directory: ProfileDirectory,
    ) : ProfilePickerState

    /** The local store failed (keystore busy): nothing to show; retry. */
    data class Failed(
        val error: Exception,
    ) : ProfilePickerState
}

/** What picking a row means. */
sealed interface ProfileAction {
    /** The current profile: just close. */
    data object Stay : ProfileAction

    data class Switch(
        val deviceKeyId: Long,
    ) : ProfileAction

    /** Not stored on this TV: pair it (the user approves as that profile). */
    data object Pair : ProfileAction

    companion object {
        fun of(choice: ProfileChoice): ProfileAction =
            when {
                choice.current -> Stay
                choice.onThisTv -> Switch(choice.deviceKeyId)
                else -> Pair
            }
    }
}

/** Loads the picker's list (see [carryOut] for what a pick does). */
class ProfilePicker(
    private val sessions: ProfileSessions,
    private val scope: CoroutineScope,
) {
    private val _state = MutableStateFlow<ProfilePickerState>(ProfilePickerState.Loading)
    val state: StateFlow<ProfilePickerState> = _state.asStateFlow()
    private var job: Job? = null

    @Suppress("TooGenericExceptionCaught") // DataStore/keystore failures come as many unrelated types
    fun load() {
        job?.cancel()
        _state.value = ProfilePickerState.Loading
        job =
            scope.launch {
                _state.value =
                    try {
                        ProfilePickerState.Loaded(sessions.profiles())
                    } catch (e: CancellationException) {
                        throw e
                    } catch (e: Exception) {
                        ProfilePickerState.Failed(e)
                    }
            }
    }
}

/** Carries out a pick; the session state then drives the UI (PIN prompt, pairing, Home). */
suspend fun ProfileSessions.carryOut(action: ProfileAction) {
    when (action) {
        ProfileAction.Stay -> Unit
        is ProfileAction.Switch -> switchProfile(action.deviceKeyId)
        ProfileAction.Pair -> addProfile()
    }
}
