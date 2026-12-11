package io.github.lgldsilva.jackui.tv.core.session

import io.github.lgldsilva.jackui.tv.core.api.DeviceProfile
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

class KeyringTest {
    private val alice = StoredProfile("k-a", 7, 3, "alice")
    private val bob = StoredProfile("k-b", 9, 4, "bob")
    private val carol = StoredProfile("k-c", 11, 5, "carol")
    private val saved = StoredCredentials("s", "k-a", 7, "alice", 3, others = listOf(bob, carol))

    @Test
    fun `same person by key id, then user id, then username`() {
        assertTrue(Keyring.samePerson(alice, alice.copy(userId = 99)))
        assertTrue(Keyring.samePerson(alice, StoredProfile("x", 70, 3, "renamed")))
        assertFalse(Keyring.samePerson(alice, StoredProfile("x", 70, 4, "alice")))
        assertTrue(Keyring.samePerson(alice, StoredProfile("x", 70, null, "alice")))
        assertFalse(Keyring.samePerson(alice, StoredProfile("x", 70, null, null)))
        assertFalse(Keyring.samePerson(StoredProfile("x", 70, null, null), StoredProfile("y", 71, null, null)))
        val legacy = StoredProfile("x", StoredCredentials.NO_ID, null, "a")
        assertFalse(Keyring.samePerson(legacy, StoredProfile("y", StoredCredentials.NO_ID, null, "b")))
    }

    @Test
    fun `a new pairing becomes active and replaces the same user's older key`() {
        val next = Keyring.withNewActive(saved, StoredProfile("k-b2", 20, 4, "bob"))
        assertEquals("k-b2", next.deviceKey)
        assertEquals(20L, next.deviceKeyId)
        assertEquals(4L, next.userId)
        assertEquals(listOf(alice, carol), next.others)
        val fresh = Keyring.withNewActive(StoredCredentials("s"), alice)
        assertEquals(StoredCredentials("s", "k-a", 7, "alice", 3), fresh)
    }

    @Test
    fun `activate swaps the active profile with a stored one`() {
        val next = Keyring.activate(saved, 11)!!
        assertEquals("k-c", next.deviceKey)
        assertEquals(listOf(alice, bob), next.others)
        assertNull(Keyring.activate(saved, 99))
        val noActive = StoredCredentials("s", others = listOf(bob))
        assertEquals(emptyList(), Keyring.activate(noActive, 9)!!.others)
    }

    @Test
    fun `forgetting keys keeps the rest`() {
        assertEquals(StoredCredentials("s", others = listOf(bob, carol)), Keyring.withoutActive(saved))
        assertEquals(listOf(carol), Keyring.withoutOther(saved, 9).others)
    }

    @Test
    fun `local list puts the active profile first`() {
        val local = Keyring.local(saved)
        assertEquals(listOf(7L, 9L, 11L), local.map { it.deviceKeyId })
        assertEquals(listOf(true, false, false), local.map { it.current })
        assertTrue(local.all { it.onThisTv && it.hasPin == null })
        val nameless = Keyring.local(StoredCredentials("s", others = listOf(StoredProfile("k", 5))))
        assertEquals("#5", nameless.single().username)
        assertFalse(nameless.single().current)
    }

    @Test
    fun `merge marks stored keys, keeps unlisted local ones, current first`() {
        val listed =
            listOf(
                DeviceProfile(30, 6, "dave", false),
                DeviceProfile(9, 4, "bob", true),
                DeviceProfile(7, 3, "alice", false),
            )
        val merged = Keyring.merge(saved, listed)
        assertEquals(listOf("alice", "bob", "carol", "dave"), merged.map { it.username })
        assertEquals(listOf(true, false, false, false), merged.map { it.current })
        assertEquals(listOf(true, true, true, false), merged.map { it.onThisTv })
        assertEquals(listOf(false, true, null, false), merged.map { it.hasPin })
        // a stored key of the same user under another id is stale: not "on this TV"
        val stale = Keyring.merge(saved, listOf(DeviceProfile(40, 4, "bob", false)))
        assertFalse(stale.first { it.deviceKeyId == 40L }.onThisTv)
    }
}
