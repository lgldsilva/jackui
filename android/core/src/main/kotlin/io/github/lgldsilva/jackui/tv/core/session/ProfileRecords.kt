package io.github.lgldsilva.jackui.tv.core.session

import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json

/** At-rest layout of the other profiles' keys: a JSON list whose keys are already sealed. */
internal object ProfileRecords {
    @Serializable
    data class Record(
        val sealedKey: String,
        val deviceKeyId: Long,
        val userId: Long? = null,
        val username: String? = null,
    )

    private val json = Json { ignoreUnknownKeys = true }

    fun encode(records: List<Record>): String = json.encodeToString(records)

    /** null = corrupt (not this layout): the caller drops it. */
    fun decode(raw: String): List<Record>? =
        try {
            json.decodeFromString<List<Record>>(raw)
        } catch (e: IllegalArgumentException) {
            // SerializationException included
            null
        }
}
