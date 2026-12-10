package io.github.lgldsilva.jackui.tv.ui.search

import android.app.Activity
import android.content.ActivityNotFoundException
import android.content.Context
import android.content.Intent
import android.speech.RecognizerIntent
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.platform.LocalContext

/** Android TV voice search through the system recognizer (`RecognizerIntent`). */
class VoiceSearch internal constructor(
    /** False when no recognizer is installed: the mic button is hidden. */
    val available: Boolean,
    private val launch: () -> Boolean,
) {
    /** Starts listening; false when the recognizer vanished meanwhile (the screen shows a hint). */
    fun start(): Boolean = launch()
}

private fun recognizerIntent(prompt: String): Intent =
    Intent(RecognizerIntent.ACTION_RECOGNIZE_SPEECH)
        .putExtra(RecognizerIntent.EXTRA_LANGUAGE_MODEL, RecognizerIntent.LANGUAGE_MODEL_FREE_FORM)
        .putExtra(RecognizerIntent.EXTRA_MAX_RESULTS, MAX_RESULTS)
        .putExtra(RecognizerIntent.EXTRA_PROMPT, prompt)

private const val MAX_RESULTS = 3

private fun hasRecognizer(context: Context): Boolean =
    runCatching { recognizerIntent("").resolveActivity(context.packageManager) != null }.getOrDefault(false)

/**
 * [onResult] gets the recognizer's alternatives (best first; null when the
 * user cancelled). Safe fallback: without a recognizer [VoiceSearch.available]
 * is false, and a launch that still fails returns false instead of crashing.
 */
@Composable
fun rememberVoiceSearch(
    prompt: String,
    onResult: (List<String?>?) -> Unit,
): VoiceSearch {
    val context = LocalContext.current
    val launcher =
        rememberLauncherForActivityResult(ActivityResultContracts.StartActivityForResult()) { result ->
            val spoken =
                if (result.resultCode == Activity.RESULT_OK) result.data?.getStringArrayListExtra(RecognizerIntent.EXTRA_RESULTS) else null
            onResult(spoken)
        }
    return remember(context, prompt) {
        VoiceSearch(hasRecognizer(context)) {
            try {
                launcher.launch(recognizerIntent(prompt))
                true
            } catch (e: ActivityNotFoundException) {
                false
            }
        }
    }
}
