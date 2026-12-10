package io.github.lgldsilva.jackui.tv

import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import dagger.hilt.android.AndroidEntryPoint
import io.github.lgldsilva.jackui.tv.ui.AppRoot
import io.github.lgldsilva.jackui.tv.ui.theme.JackuiTheme

@AndroidEntryPoint
class MainActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContent {
            JackuiTheme {
                AppRoot()
            }
        }
    }
}
