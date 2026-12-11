package io.github.lgldsilva.jackui.tv.core.session

import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertIs

@OptIn(kotlinx.coroutines.ExperimentalCoroutinesApi::class)
class ProfilePickerTest {
    private class Fake : ProfileSessions {
        var dir: ProfileDirectory = ProfileDirectory(emptyList(), listed = true)
        var failure: Exception? = null
        val calls = mutableListOf<String>()

        override suspend fun profiles(): ProfileDirectory {
            failure?.let { throw it }
            return dir
        }

        override suspend fun switchProfile(deviceKeyId: Long) {
            calls += "switch:$deviceKeyId"
        }

        override suspend fun addProfile() {
            calls += "add"
        }
    }

    @Test
    fun `loads the directory, failures become Failed and a reload recovers`() {
        val scope = TestScope(StandardTestDispatcher())
        val fake = Fake()
        val picker = ProfilePicker(fake, scope)
        assertEquals(ProfilePickerState.Loading, picker.state.value)
        fake.failure = TransientStorageException(java.io.IOException("busy"))
        picker.load()
        scope.advanceUntilIdle()
        assertIs<ProfilePickerState.Failed>(picker.state.value)
        fake.failure = null
        val choice = ProfileChoice(1, "a", false, onThisTv = true, current = true)
        fake.dir = ProfileDirectory(listOf(choice), listed = true)
        picker.load()
        assertEquals(ProfilePickerState.Loading, picker.state.value)
        picker.load() // a second load cancels the first
        scope.advanceUntilIdle()
        assertEquals(ProfilePickerState.Loaded(fake.dir), picker.state.value)
    }

    @Test
    fun `a pick switches, pairs or stays`() =
        runTest {
            val c = ProfileChoice(9, "bob", true, onThisTv = true, current = false)
            assertEquals(ProfileAction.Switch(9), ProfileAction.of(c))
            assertEquals(ProfileAction.Stay, ProfileAction.of(c.copy(current = true)))
            assertEquals(ProfileAction.Pair, ProfileAction.of(c.copy(onThisTv = false)))
            val fake = Fake()
            fake.carryOut(ProfileAction.Stay)
            fake.carryOut(ProfileAction.Switch(9))
            fake.carryOut(ProfileAction.Pair)
            assertEquals(listOf("switch:9", "add"), fake.calls)
        }
}
