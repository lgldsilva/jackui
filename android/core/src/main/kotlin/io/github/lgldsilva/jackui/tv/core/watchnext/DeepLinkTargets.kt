package io.github.lgldsilva.jackui.tv.core.watchnext

import io.github.lgldsilva.jackui.tv.core.catalog.DetailsTarget
import io.github.lgldsilva.jackui.tv.core.catalog.PlayRequest

/**
 * What a launcher row opens. Only the info-hash travels in the link, so the
 * page is built like one restored from saved state (bare magnet, `restored`):
 * the player activates the torrent itself and Details reads the active
 * torrent first, never replacing the library's portable magnet.
 */
fun DeepLink.playRequest(): PlayRequest? =
    (this as? DeepLink.Play)?.let {
        PlayRequest(it.infoHash, it.fileIndex, it.title, DetailsTarget.bareMagnet(it.infoHash), it.startSeconds, restored = true)
    }

fun DeepLink.detailsTarget(): DetailsTarget? =
    (this as? DeepLink.Details)?.let {
        DetailsTarget(it.title, DetailsTarget.bareMagnet(it.infoHash), it.infoHash, resumeSeconds = it.startSeconds, restored = true)
    }
