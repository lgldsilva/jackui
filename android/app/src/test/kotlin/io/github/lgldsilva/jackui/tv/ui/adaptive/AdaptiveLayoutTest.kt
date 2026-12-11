package io.github.lgldsilva.jackui.tv.ui.adaptive

import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Column
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.DeviceConfigurationOverride
import androidx.compose.ui.test.ForcedSize
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.unit.DpSize
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.tv.material3.Card
import androidx.tv.material3.Text
import io.github.lgldsilva.jackui.tv.core.layout.DisplayTraits
import io.github.lgldsilva.jackui.tv.core.layout.FormFactor
import io.github.lgldsilva.jackui.tv.ui.PHONE_QUALIFIERS
import io.github.lgldsilva.jackui.tv.ui.TV_QUALIFIERS
import io.github.lgldsilva.jackui.tv.ui.common.TextButton
import io.github.lgldsilva.jackui.tv.ui.common.tapToClick
import io.github.lgldsilva.jackui.tv.ui.theme.JackuiTheme
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.annotation.Config

/** The form factor each device configuration resolves to, and taps on the tv-material clickables. */
@RunWith(AndroidJUnit4::class)
@Config(sdk = [35], qualifiers = PHONE_QUALIFIERS)
class AdaptiveLayoutTest {
    @get:Rule
    val compose = createComposeRule()

    private var form: FormFactor? = null
    private var traits: DisplayTraits? = null

    @Composable
    private fun Probe() {
        JackuiTheme {
            form = LocalFormFactor.current
            traits = LocalDisplayTraits.current
        }
    }

    private fun resolve(wrap: @Composable (@Composable () -> Unit) -> Unit = { it() }): FormFactor {
        compose.setContent { wrap { Probe() } }
        compose.waitForIdle()
        return form!!
    }

    @Test
    fun aPhoneHeldUprightGetsThePhoneLayout() {
        assertEquals(FormFactor.PHONE, resolve())
        val t = traits!!
        assertEquals(411, t.smallestWidthDp)
        assertTrue(t.touchscreen)
        assertFalse(t.television)
    }

    @Test
    @Config(qualifiers = "en-rUS-w891dp-h411dp-land-finger")
    fun aPhoneOnItsSideGetsTheWideTouchLayout() {
        assertEquals(FormFactor.TABLET, resolve())
    }

    @Test
    @Config(qualifiers = TV_QUALIFIERS)
    fun aTvKeepsTheDpadLayout() {
        assertEquals(FormFactor.TV, resolve())
        assertTrue(traits!!.television)
    }

    @Test
    @Config(qualifiers = "en-rUS-w411dp-h891dp-port-notouch")
    fun aDeviceWithoutATouchscreenFallsBackToTheDpadLayout() {
        assertEquals(FormFactor.TV, resolve())
    }

    @Test
    fun theWidthTheContentGetsDecidesNotTheScreen() {
        // A wide window (tablet, split screen) forced on the same phone configuration, and back to compact.
        assertEquals(
            FormFactor.TABLET,
            resolve {
                DeviceConfigurationOverride(DeviceConfigurationOverride.ForcedSize(DpSize(840.dp, 1200.dp)), it)
            },
        )
    }

    @Test
    fun aCompactForcedSizeIsAPhoneEvenOnAWideScreen() {
        assertEquals(
            FormFactor.PHONE,
            resolve { DeviceConfigurationOverride(DeviceConfigurationOverride.ForcedSize(DpSize(360.dp, 640.dp)), it) },
        )
    }

    @Test
    fun outsideTheThemeTheLayoutIsTheTvOne() {
        compose.setContent { form = LocalFormFactor.current }
        compose.waitForIdle()
        assertEquals(FormFactor.TV, form)
        assertEquals(Dimens(58.dp, 32.dp, 16.dp, 168.dp, 240.dp, 20.dp, 24.dp), FormFactor.TV.dimens)
    }

    @Test
    fun tvMaterialClickablesReactToATapButNotWhenDisabled() {
        val clicks = mutableListOf<String>()
        compose.setContent {
            JackuiTheme {
                Column {
                    TextButton("button", { clicks += "button" })
                    TextButton("disabled", { clicks += "disabled" }, enabled = false)
                    val source = remember { MutableInteractionSource() }
                    val onCard = { clicks += "card" }
                    Card(onCard, Modifier.tapToClick(source, onClick = onCard), interactionSource = source) { Text("card") }
                }
            }
        }
        compose.onNodeWithText("button").performClick()
        compose.onNodeWithText("card").performClick()
        compose.onNodeWithText("disabled").performClick()
        compose.waitForIdle()
        assertEquals(listOf("button", "card"), clicks)
    }
}
