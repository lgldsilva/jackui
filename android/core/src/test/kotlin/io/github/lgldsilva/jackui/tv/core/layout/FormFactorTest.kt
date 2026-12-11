package io.github.lgldsilva.jackui.tv.core.layout

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class FormFactorTest {
    private val phone = DisplayTraits(television = false, leanback = false, touchscreen = true, widthDp = 411, smallestWidthDp = 411)

    @Test
    fun `television, leanback and touchless devices keep the D-pad layout at any width`() {
        assertEquals(FormFactor.TV, FormFactors.resolve(phone.copy(television = true, widthDp = 960)))
        assertEquals(FormFactor.TV, FormFactors.resolve(phone.copy(television = true)))
        assertEquals(FormFactor.TV, FormFactors.resolve(phone.copy(leanback = true)))
        assertEquals(FormFactor.TV, FormFactors.resolve(phone.copy(touchscreen = false, widthDp = 1280)))
    }

    @Test
    fun `touch devices split at the compact width`() {
        assertEquals(FormFactor.PHONE, FormFactors.resolve(phone))
        assertEquals(FormFactor.PHONE, FormFactors.resolve(phone.copy(widthDp = FormFactors.COMPACT_MAX_WIDTH_DP - 1)))
        assertEquals(FormFactor.TABLET, FormFactors.resolve(phone.copy(widthDp = FormFactors.COMPACT_MAX_WIDTH_DP)))
        assertEquals(FormFactor.TABLET, FormFactors.resolve(phone.copy(widthDp = 891)), "phone in landscape")
        assertEquals(FormFactor.TABLET, FormFactors.resolve(phone.copy(widthDp = 0)), "unknown width is wide")
    }

    @Test
    fun `flags per form factor`() {
        assertFalse(FormFactor.TV.touch)
        assertTrue(FormFactor.PHONE.touch)
        assertTrue(FormFactor.TABLET.touch)
        assertTrue(FormFactor.PHONE.bottomNavigation)
        assertFalse(FormFactor.TABLET.bottomNavigation)
        assertFalse(FormFactor.TV.bottomNavigation)
    }

    @Test
    fun `only handhelds turn the player to landscape, whatever the current orientation`() {
        assertTrue(FormFactors.playerPrefersLandscape(phone))
        assertTrue(FormFactors.playerPrefersLandscape(phone.copy(widthDp = 891)), "already rotated: still a handheld")
        assertFalse(FormFactors.playerPrefersLandscape(phone.copy(smallestWidthDp = 800, widthDp = 1280)), "tablet")
        assertFalse(FormFactors.playerPrefersLandscape(phone.copy(smallestWidthDp = 0)), "unknown")
        assertFalse(FormFactors.playerPrefersLandscape(phone.copy(television = true)))
    }
}
