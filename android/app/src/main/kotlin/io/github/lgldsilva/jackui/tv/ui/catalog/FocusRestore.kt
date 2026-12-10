package io.github.lgldsilva.jackui.tv.ui.catalog

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester

/**
 * Remembers which item opened Details so focus lands back on it when the
 * screen is shown again (D-pad users would otherwise start over from the rail).
 * The restore fires once per return, not every time the item scrolls back in.
 */
class FocusMemory internal constructor(
    private val saved: () -> String?,
    private val save: (String) -> Unit,
    private val pending: () -> Boolean,
    private val done: () -> Unit,
) {
    fun remember(key: String) = save(key)

    fun shouldRestore(key: String): Boolean = pending() && saved() == key

    fun restored() = done()
}

@Composable
fun rememberFocusMemory(): FocusMemory {
    var last by rememberSaveable { mutableStateOf<String?>(null) }
    var pending by remember { mutableStateOf(last != null) }
    return remember { FocusMemory({ last }, { last = it }, { pending }, { pending = false }) }
}

/** Requests focus for [key] when [memory] says it opened the last Details. */
@Composable
fun Modifier.restoreFocus(
    memory: FocusMemory,
    key: String,
): Modifier {
    if (!memory.shouldRestore(key)) return this
    val requester = remember { FocusRequester() }
    LaunchedEffect(key) {
        runCatching { requester.requestFocus() }
        memory.restored()
    }
    return this.focusRequester(requester)
}
