package io.github.lgldsilva.jackui.tv

import android.content.Intent
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import dagger.hilt.android.AndroidEntryPoint
import io.github.lgldsilva.jackui.tv.ui.AppRoot
import io.github.lgldsilva.jackui.tv.ui.DeepLinkInbox
import io.github.lgldsilva.jackui.tv.ui.theme.JackuiTheme
import javax.inject.Inject

@AndroidEntryPoint
class MainActivity : ComponentActivity() {
    @Inject lateinit var deepLinks: DeepLinkInbox

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        // A recreated activity gets its old intent again: its link was already handled.
        if (savedInstanceState == null) deepLinks.offer(intent)
        setContent {
            JackuiTheme {
                AppRoot()
            }
        }
    }

    /** singleTask: a Watch Next row picked while the app runs lands here. */
    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        deepLinks.offer(intent)
    }
}
