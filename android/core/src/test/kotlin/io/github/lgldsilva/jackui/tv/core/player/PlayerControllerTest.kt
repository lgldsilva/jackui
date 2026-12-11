package io.github.lgldsilva.jackui.tv.core.player

import io.github.lgldsilva.jackui.tv.core.api.ApiAuth
import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.api.OnlineSubtitle
import io.github.lgldsilva.jackui.tv.core.api.PlayerApi
import io.github.lgldsilva.jackui.tv.core.api.SidecarSubtitle
import io.github.lgldsilva.jackui.tv.core.api.StreamProbe
import io.github.lgldsilva.jackui.tv.core.catalog.FakeAuth
import io.github.lgldsilva.jackui.tv.core.catalog.H1
import io.github.lgldsilva.jackui.tv.core.catalog.PlayRequest
import io.github.lgldsilva.jackui.tv.core.session.MemoryKv
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.Job
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import java.io.IOException
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertIs
import kotlin.test.assertNull
import kotlin.test.assertTrue

class FakePlayerApi : PlayerApi {
    val calls = mutableListOf<String>()
    var probe: suspend (String) -> StreamProbe = { probe(playMethod = "direct") }
    var sidecars: suspend () -> List<SidecarSubtitle> = { emptyList() }
    var online: suspend () -> List<OnlineSubtitle> = { emptyList() }
    var save: suspend () -> Unit = {}
    val saved = mutableListOf<Pair<Double, Double>>()
    var activate: suspend () -> Unit = {}
    var subtitle: suspend (String) -> String = { "WEBVTT\n\n00:00.000 --> 00:01.000\nhi\n" }

    override suspend fun subtitleText(
        auth: ApiAuth,
        url: String,
    ): String {
        calls += "subtitle:$url"
        return subtitle(url)
    }

    override suspend fun activate(
        auth: ApiAuth,
        magnet: String,
        infoHash: String,
    ) {
        calls += "activate"
        activate()
    }

    override suspend fun probe(
        auth: ApiAuth,
        infoHash: String,
        fileIndex: Int,
        caps: String,
    ): StreamProbe {
        calls += "probe:$caps"
        return probe(caps)
    }

    override suspend fun sidecars(
        auth: ApiAuth,
        infoHash: String,
        fileIndex: Int,
    ): List<SidecarSubtitle> {
        calls += "sidecars"
        return sidecars()
    }

    override suspend fun onlineSubtitles(
        auth: ApiAuth,
        infoHash: String,
        fileIndex: Int,
        languages: String,
    ): List<OnlineSubtitle> {
        calls += "online:$languages"
        return online()
    }

    override suspend fun openViewer(
        auth: ApiAuth,
        infoHash: String,
        playbackId: String,
    ) {
        calls += "open:$playbackId"
    }

    override suspend fun closeViewer(
        auth: ApiAuth,
        infoHash: String,
        playbackId: String,
    ) {
        calls += "close:$playbackId"
    }

    override suspend fun saveProgress(
        auth: ApiAuth,
        infoHash: String,
        fileIndex: Int,
        positionSec: Double,
        durationSec: Double,
    ) {
        calls += "save"
        save()
        saved += positionSec to durationSec
    }
}

@OptIn(ExperimentalCoroutinesApi::class)
class PlayerControllerTest {
    private val api = FakePlayerApi()
    private val auth = FakeAuth()
    private val kv = MemoryKv()
    private val prefs = StoredTrackPreferences(kv)
    private val request = PlayRequest(H1, 1, "Movie", "magnet:?xt=urn:btih:$H1", startSeconds = 30.0)
    private val caps = DeviceCapabilities(DeviceCapabilities.CONTAINERS, setOf("h264"), setOf("aac"))

    private fun TestScope.controller(
        config: PlayerConfig = PlayerConfig(retryDelayMs = 10),
        screen: CoroutineScope = this,
        req: PlayRequest = request,
    ) = PlayerController(
        PlayerRepository(api, auth),
        screen,
        this,
        req,
        { caps },
        prefs,
        "pt-BR,en",
        config,
        clock = { testScheduler.currentTime },
        newPlaybackId = { "pb1" },
        capsDispatcher = Dispatchers.Unconfined,
    )

    private fun assertSideLoaded(
        expected: SubtitleOption,
        actual: SubtitleOption?,
    ) {
        assertEquals(expected.id, actual?.id)
        assertTrue(actual!!.url.startsWith("data:${expected.mimeType};base64,"))
    }

    private fun active(c: PlayerController) = assertIs<PlayerState.Active>(c.state.value)

    @Test
    fun `direct play starts at the resume point with a lease`() =
        runTest {
            val c = controller()
            c.start()
            c.start() // ignored while preparing
            advanceUntilIdle()
            val a = active(c)
            assertEquals(PlayMode.DIRECT, a.session.mode)
            assertEquals("https://jackui.example.com/api/stream/$H1/1", a.session.mediaUrl)
            assertEquals(30_000, a.session.startPositionMs)
            assertEquals(1, a.session.generation)
            assertTrue("open:pb1" in api.calls)
            assertEquals(1, api.calls.count { it.startsWith("probe:") })
            assertTrue(api.calls.first { it.startsWith("probe:") }.contains("h264"))
        }

    @Test
    fun `HLS when the server says transcode, with the saved audio and subtitle`() =
        runTest {
            api.probe = {
                probe(playMethod = "transcode", reason = "vcodec=hevc")
                    .copy(audio = listOf(track(1, default = true), track(2, "ac3")), subtitles = listOf(track(3, "subrip")))
            }
            api.sidecars = { listOf(SidecarSubtitle(9, "a/pt.srt", "pt", "srt")) }
            prefs.saveAudio(request, "a:2")
            prefs.saveSubtitle(request, "s:9")
            val c = controller()
            c.start()
            advanceUntilIdle()
            val a = active(c)
            assertEquals(PlayMode.HLS, a.session.mode)
            assertEquals("vcodec=hevc", a.session.reason)
            assertTrue(a.session.mediaUrl.endsWith("index.m3u8?audio=2&playback=pb1"))
            assertEquals("s:9", a.session.subtitle!!.id)
            assertEquals(listOf("e:3", "s:9"), a.tracks.subtitles.map { it.id })
            assertNull(a.tracks.nativeAudioOrdinal)
        }

    @Test
    fun `probe retries transient errors then fails`() =
        runTest {
            var n = 0
            api.probe = {
                n++
                if (n < 3) throw ApiException.Http(502, "busy", null) else probe(playMethod = "direct")
            }
            val c = controller()
            c.start()
            advanceUntilIdle()
            active(c)
            assertEquals(3, n)

            api.probe = { throw ApiException.Http(404, null, null) }
            val d = controller()
            d.start()
            advanceUntilIdle()
            assertIs<ApiException.Http>(assertIs<PlayerState.Failed>(d.state.value).error)
            api.probe = { probe(playMethod = "direct") }
            d.retry()
            advanceUntilIdle()
            active(d)
            assertEquals(1, api.calls.count { it == "open:pb1" } - 1) // the second controller opened its lease once
        }

    @Test
    fun `sidecar failure does not block playback`() =
        runTest {
            api.sidecars = { throw IOException("x") }
            val c = controller()
            c.start()
            advanceUntilIdle()
            assertTrue(active(c).tracks.subtitles.isEmpty())
        }

    @Test
    fun `decoder error falls back to HLS once, then fails`() =
        runTest {
            val c = controller()
            c.start()
            advanceUntilIdle()
            c.onProgress(60_000, 3_600_000, playing = true)
            c.onError(PlaybackFailure.DECODER)
            val a = active(c)
            assertEquals(PlayMode.HLS, a.session.mode)
            assertEquals("fallback", a.session.reason)
            assertEquals(60_000, a.session.startPositionMs)
            assertEquals(2, a.session.generation)
            c.onError(PlaybackFailure.DECODER)
            assertIs<PlaybackException>(assertIs<PlayerState.Failed>(c.state.value).error)
            c.retry()
            assertEquals(3, active(c).session.generation)
            assertEquals(PlayMode.HLS, active(c).session.mode)
        }

    @Test
    fun `network errors reload with backoff up to the cap`() =
        runTest {
            val c = controller(PlayerConfig(retryDelayMs = 10, maxReloads = 2))
            c.start()
            advanceUntilIdle()
            c.onError(PlaybackFailure.NETWORK)
            c.onError(PlaybackFailure.NETWORK) // ignored while a reload is pending
            advanceUntilIdle()
            assertEquals(2, active(c).session.generation)
            c.onError(PlaybackFailure.NETWORK)
            advanceUntilIdle()
            assertEquals(3, active(c).session.generation)
            c.onError(PlaybackFailure.NETWORK)
            assertIs<PlaybackException>(assertIs<PlayerState.Failed>(c.state.value).error)
            c.onError(PlaybackFailure.NETWORK) // no-op when not active
        }

    @Test
    fun `playback moving again resets the reload budget`() =
        runTest {
            val c = controller(PlayerConfig(retryDelayMs = 10, maxReloads = 1))
            c.start()
            advanceUntilIdle()
            c.onError(PlaybackFailure.NETWORK)
            advanceUntilIdle()
            c.onProgress(40_000, 0, playing = true)
            c.onError(PlaybackFailure.NETWORK)
            advanceUntilIdle()
            assertEquals(3, active(c).session.generation)
        }

    @Test
    fun `401 renews the token and reloads once`() =
        runTest {
            val c = controller()
            c.start()
            advanceUntilIdle()
            c.onError(PlaybackFailure.AUTH)
            advanceUntilIdle()
            assertEquals(1, auth.invalidations)
            assertEquals(2, active(c).session.generation)
            c.onError(PlaybackFailure.AUTH)
            assertIs<ApiException.Unauthorized>(assertIs<PlayerState.Failed>(c.state.value).error)
        }

    @Test
    fun `other errors on HLS fail`() =
        runTest {
            api.probe = { probe(playMethod = "transcode") }
            val c = controller()
            c.start()
            advanceUntilIdle()
            c.onError(PlaybackFailure.OTHER)
            assertIs<PlayerState.Failed>(c.state.value)
        }

    @Test
    fun `audio switch is native on direct play and on HLS renditions, a reload otherwise`() =
        runTest {
            api.probe = { probe(playMethod = "direct").copy(audio = listOf(track(1), track(2))) }
            val c = controller()
            c.start()
            advanceUntilIdle()
            assertEquals(0, active(c).tracks.nativeAudioOrdinal)
            c.selectAudio(active(c).tracks.audio[1])
            advanceUntilIdle()
            assertEquals(1, active(c).tracks.nativeAudioOrdinal)
            assertEquals(1, active(c).session.generation)
            assertEquals("a:2", kv.map["player.audio.$H1.1"])

            api.probe = { probe(playMethod = "transcode").copy(audio = listOf(track(1), track(2))) }
            val h = controller()
            h.start()
            advanceUntilIdle()
            h.selectAudio(active(h).tracks.audio[1])
            assertEquals(2, active(h).session.generation)
            assertTrue(active(h).session.mediaUrl.contains("audio=2"))
            h.onTracksAvailable(2)
            h.selectAudio(active(h).tracks.audio[0])
            assertEquals(2, active(h).session.generation)
            assertEquals(0, active(h).tracks.nativeAudioOrdinal)
        }

    @Test
    fun `subtitle switch reloads at the current position and is remembered`() =
        runTest {
            api.probe = { probe(playMethod = "transcode").copy(subtitles = listOf(track(4, "subrip", "eng"))) }
            val c = controller()
            c.start()
            advanceUntilIdle()
            c.onProgress(90_000, 0, playing = false)
            val sub = active(c).tracks.subtitles.single()
            c.selectSubtitle(sub)
            advanceUntilIdle()
            assertSideLoaded(sub, active(c).session.subtitle)
            assertEquals(90_000, active(c).session.startPositionMs)
            assertEquals("e:4", kv.map["player.sub.$H1.1"])
            c.selectSubtitle(sub) // same choice: nothing to do
            assertEquals(2, active(c).session.generation)
            c.selectSubtitle(null)
            advanceUntilIdle()
            assertNull(active(c).session.subtitle)
            assertEquals(3, active(c).session.generation)
            assertEquals(TrackMenu.OFF, kv.map["player.sub.$H1.1"])
        }

    @Test
    fun `direct play shows embedded text natively without extraction or reload`() =
        runTest {
            val subs = listOf(track(3, "hdmv_pgs_subtitle", "eng").copy(image = true), track(4, "subrip", "por"))
            api.probe = { probe(playMethod = "direct").copy(subtitles = subs) }
            val c = controller()
            c.start()
            advanceUntilIdle()
            val sub = active(c).tracks.subtitles.single()
            c.selectSubtitle(sub)
            assertEquals(1, active(c).session.generation)
            assertNull(active(c).session.subtitle)
            assertEquals(1, active(c).tracks.nativeTextOrdinal) // the bitmap stream still counts in the container
            c.onError(PlaybackFailure.DECODER) // the HLS fallback side-loads it instead
            advanceUntilIdle() // after fetching it
            assertSideLoaded(sub, active(c).session.subtitle)
            assertNull(active(c).tracks.nativeTextOrdinal)
            c.selectSubtitle(null)
            assertNull(active(c).session.subtitle)
        }

    @Test
    fun `online search appends results once`() =
        runTest {
            val gate = CompletableDeferred<Unit>()
            api.online = {
                gate.await()
                listOf(OnlineSubtitle("77", "pt-BR", null, 1, hearingImpaired = false, forced = false, primaryFormat = ".srt"))
            }
            val c = controller()
            c.searchOnline() // not active yet: ignored
            c.start()
            advanceUntilIdle()
            c.searchOnline()
            runCurrent()
            assertEquals(OnlineSearch.LOADING, active(c).tracks.online)
            c.searchOnline() // already loading
            gate.complete(Unit)
            advanceUntilIdle()
            assertEquals(OnlineSearch.DONE, active(c).tracks.online)
            assertEquals(listOf("o:77"), active(c).tracks.subtitles.map { it.id })
            c.searchOnline()
            advanceUntilIdle()
            assertEquals(1, active(c).tracks.subtitles.size)
            assertEquals(2, api.calls.count { it == "online:pt-BR,en" })

            api.online = { emptyList() }
            val e = controller()
            e.start()
            advanceUntilIdle()
            e.searchOnline()
            advanceUntilIdle()
            assertEquals(OnlineSearch.EMPTY, active(e).tracks.online)
            api.online = { throw IOException("x") }
            e.searchOnline()
            advanceUntilIdle()
            assertEquals(OnlineSearch.FAILED, active(e).tracks.online)
        }

    @Test
    fun `progress heartbeats, pause, end and failed saves`() =
        runTest {
            val c = controller(PlayerConfig(progressIntervalMs = 15_000, retryDelayMs = 10))
            c.start()
            advanceUntilIdle()
            c.onProgress(31_000, 100_000, playing = true)
            advanceUntilIdle()
            assertEquals(listOf(31.0 to 100.0), api.saved)
            c.onProgress(35_000, 100_000, playing = true) // not due yet
            c.onPaused()
            advanceUntilIdle()
            assertEquals(35.0, api.saved.last().first)
            c.onPaused() // nothing new
            advanceUntilIdle()
            assertEquals(2, api.saved.size)
            api.save = { throw IOException("down") }
            c.onEnded()
            advanceUntilIdle()
            api.save = {}
            c.onPaused() // the failed end-save is retried
            advanceUntilIdle()
            assertEquals(100.0 to 100.0, api.saved.last())
        }

    @Test
    fun `close saves the final position and releases the lease once`() =
        runTest {
            val c = controller()
            c.start()
            advanceUntilIdle()
            c.onProgress(1_200_000, 2_000_000, playing = false)
            val r = c.close()
            assertEquals(PlaybackResult(H1, 1, 1200.0, 2000.0), r)
            assertEquals(r, c.close())
            advanceUntilIdle()
            assertEquals(listOf(1200.0 to 2000.0), api.saved)
            assertEquals(1, api.calls.count { it == "close:pb1" })
            // Everything is inert after close.
            c.start()
            c.retry()
            c.onProgress(1_300_000, 2_000_000, playing = true)
            c.onPaused()
            c.onEnded()
            c.onError(PlaybackFailure.NETWORK)
            c.selectAudio(AudioOption(track(1), 0))
            c.selectSubtitle(null)
            c.searchOnline()
            advanceUntilIdle()
            assertEquals(1, api.saved.size)
        }

    @Test
    fun `close while preparing cancels and skips the lease`() =
        runTest {
            val gate = CompletableDeferred<StreamProbe>()
            api.probe = { gate.await() }
            val c = controller()
            c.start()
            runCurrent()
            c.close()
            advanceUntilIdle()
            assertTrue(api.calls.none { it.startsWith("open") || it.startsWith("close") || it == "save" })
            assertIs<PlayerState.Preparing>(c.state.value)
        }

    @Test
    fun `no session fails as unauthorized`() =
        runTest {
            auth.auth = null
            val c = controller()
            c.start()
            advanceUntilIdle()
            assertIs<ApiException.Unauthorized>(assertIs<PlayerState.Failed>(c.state.value).error)
        }

    @Test
    fun `calls before the player is active or after close are ignored`() =
        runTest {
            val c = controller()
            c.selectAudio(AudioOption(track(1), 0))
            c.selectSubtitle(null)
            c.onError(PlaybackFailure.NETWORK)
            assertEquals(PlaybackResult(H1, 1, 30.0, 0.0), c.close()) // closed before start: nothing to release
            advanceUntilIdle()
            assertTrue(api.calls.isEmpty())
            assertTrue(kv.map.isEmpty())
        }

    @Test
    fun `a non-decoder error on direct play fails instead of transcoding`() =
        runTest {
            val c = controller()
            c.start()
            advanceUntilIdle()
            c.onError(PlaybackFailure.OTHER)
            assertIs<PlaybackException>(assertIs<PlayerState.Failed>(c.state.value).error)
        }

    @Test
    fun `leaving right after a pause still delivers that save`() =
        runTest {
            val gate = CompletableDeferred<Unit>()
            api.save = { gate.await() }
            val page = Job()
            val c = controller(screen = CoroutineScope(coroutineContext + page))
            c.start()
            advanceUntilIdle()
            c.onProgress(120_000, 600_000, playing = false)
            c.onPaused()
            runCurrent()
            c.close()
            page.cancel() // the screen's scope dies with the page
            gate.complete(Unit)
            advanceUntilIdle()
            assertEquals(listOf(120.0 to 600.0), api.saved)
            assertTrue(api.calls.indexOf("close:pb1") > api.calls.indexOf("save"))
        }

    @Test
    fun `leaving while preparing keeps the resume point and saves nothing`() =
        runTest {
            api.probe = { awaitCancellation() }
            val c = controller()
            c.start()
            runCurrent()
            c.onProgress(0, 0, playing = false) // the empty player reports 0
            assertEquals(PlaybackResult(H1, 1, 30.0, 0.0), c.close())
            advanceUntilIdle()
            assertTrue("save" !in api.calls)
        }

    @Test
    fun `a delayed network reload uses the latest choices and a fresh generation`() =
        runTest {
            api.probe = { probe(playMethod = "transcode").copy(subtitles = listOf(track(4, "subrip", "eng"))) }
            val c = controller()
            c.start()
            advanceUntilIdle()
            c.onError(PlaybackFailure.NETWORK)
            val sub = active(c).tracks.subtitles.single()
            c.selectSubtitle(sub) // the pending retry picks it up
            advanceUntilIdle()
            assertEquals(2, active(c).session.generation)
            assertSideLoaded(sub, active(c).session.subtitle)
            c.onError(PlaybackFailure.NETWORK)
            advanceUntilIdle()
            assertEquals(3, active(c).session.generation)
            assertSideLoaded(sub, active(c).session.subtitle)
        }

    @Test
    fun `audio the TV cannot decode goes through HLS`() =
        runTest {
            api.probe = { probe(playMethod = "direct").copy(audio = listOf(track(1), track(2, "dts"))) }
            val c = controller()
            c.start()
            advanceUntilIdle()
            c.selectAudio(active(c).tracks.audio[1])
            assertEquals(PlayMode.HLS, active(c).session.mode)
            assertEquals("acodec=dts", active(c).session.reason)
            assertTrue(active(c).session.mediaUrl.contains("audio=2"))
        }

    @Test
    fun `a remembered undecodable track starts on HLS`() =
        runTest {
            kv.map["player.audio.$H1.1"] = "a:2"
            api.probe = { probe(playMethod = "direct").copy(audio = listOf(track(1), track(2, "truehd"))) }
            val c = controller()
            c.start()
            advanceUntilIdle()
            assertEquals(PlayMode.HLS, active(c).session.mode)
            assertEquals("acodec=truehd", active(c).session.reason)
        }

    @Test
    fun `HLS renditions pick the remembered track natively once listed`() =
        runTest {
            kv.map["player.audio.$H1.1"] = "a:2"
            api.probe = { probe(playMethod = "transcode").copy(audio = listOf(track(1), track(2))) }
            val c = controller()
            c.start()
            advanceUntilIdle()
            assertNull(active(c).tracks.nativeAudioOrdinal)
            c.onTracksAvailable(2)
            assertEquals(1, active(c).tracks.nativeAudioOrdinal)
            c.onTracksAvailable(2) // already applied
            assertEquals(1, active(c).session.generation)
        }

    @Test
    fun `resync reloads where the old player stopped`() =
        runTest {
            val c = controller()
            c.resync() // nothing loaded yet
            c.start()
            advanceUntilIdle()
            c.onProgress(200_000, 0, playing = false)
            c.resync()
            assertEquals(2, active(c).session.generation)
            assertEquals(200_000, active(c).session.startPositionMs)
            c.close()
            c.resync()
            assertEquals(2, active(c).session.generation)
        }

    @Test
    fun `an online search finishing while failed survives the retry`() =
        runTest {
            val gate = CompletableDeferred<Unit>()
            api.online = {
                gate.await()
                listOf(OnlineSubtitle("77", "en", "Rel", 1, false, false, "srt"))
            }
            val c = controller()
            c.start()
            advanceUntilIdle()
            c.searchOnline()
            runCurrent()
            c.onError(PlaybackFailure.OTHER)
            gate.complete(Unit)
            advanceUntilIdle()
            c.retry()
            assertEquals(OnlineSearch.DONE, active(c).tracks.online)
            assertTrue(active(c).tracks.subtitles.any { it.id == "o:77" })
        }

    @Test
    fun `a normal play never re-adds the torrent`() =
        runTest {
            val c = controller()
            c.start()
            advanceUntilIdle()
            active(c)
            assertTrue("activate" !in api.calls) // Details already activated it (and set the library magnet)
        }

    @Test
    fun `a restored page re-activates the torrent only when the probe fails`() =
        runTest {
            var probes = 0
            api.probe = { if (probes++ == 0) throw ApiException.Http(404, null, null) else probe(playMethod = "direct") }
            val c = controller(req = request.copy(restored = true))
            c.start()
            advanceUntilIdle()
            active(c)
            assertEquals(
                listOf("probe", "activate", "probe"),
                api.calls
                    .filter {
                        it == "activate" || it.startsWith("probe")
                    }.map { it.substringBefore(':') },
            )
            val ok = controller(req = request.copy(restored = true))
            api.calls.clear()
            ok.start()
            advanceUntilIdle()
            assertTrue("activate" !in api.calls)
        }

    @Test
    fun `a restored page whose re-activation fails shows the probe error`() =
        runTest {
            api.probe = { throw ApiException.Http(404, null, null) }
            api.activate = { throw IOException("down") }
            val c = controller(req = request.copy(restored = true))
            c.start()
            advanceUntilIdle()
            assertIs<ApiException.Http>(assertIs<PlayerState.Failed>(c.state.value).error)
        }

    @Test
    fun `a side-loaded subtitle is fetched first and its failure never stops the video`() =
        runTest {
            val gate = CompletableDeferred<String>()
            api.subtitle = { gate.await() }
            api.probe = { probe(playMethod = "transcode").copy(subtitles = listOf(track(4, "subrip", "eng"))) }
            val c = controller()
            c.start()
            advanceUntilIdle()
            val sub = active(c).tracks.subtitles.single()
            c.selectSubtitle(sub)
            runCurrent()
            assertEquals(SubtitleStatus.LOADING, active(c).tracks.subtitleStatus)
            assertEquals(1, active(c).session.generation) // the video keeps going meanwhile
            assertNull(active(c).session.subtitle)
            gate.completeExceptionally(ApiException.Timeout(IOException("slow")))
            advanceUntilIdle()
            assertEquals(SubtitleStatus.FAILED, active(c).tracks.subtitleStatus)
            assertEquals(1, active(c).session.generation)
            c.selectSubtitle(null)
            api.subtitle = { "WEBVTT\n" }
            c.selectSubtitle(sub) // picking it again retries
            advanceUntilIdle()
            assertSideLoaded(sub, active(c).session.subtitle)
            assertEquals(SubtitleStatus.IDLE, active(c).tracks.subtitleStatus)
            assertEquals(1, api.calls.count { it.startsWith("subtitle:") && it.endsWith("/4") } - 1) // one retry
        }

    @Test
    fun `a subtitle that finished loading after the viewer moved on is ignored`() =
        runTest {
            val gate = CompletableDeferred<String>()
            api.subtitle = { gate.await() }
            api.probe = { probe(playMethod = "transcode").copy(subtitles = listOf(track(4, "subrip", "eng"))) }
            val c = controller()
            c.start()
            advanceUntilIdle()
            c.selectSubtitle(active(c).tracks.subtitles.single())
            runCurrent()
            c.selectSubtitle(null)
            gate.complete("WEBVTT\n")
            advanceUntilIdle()
            assertNull(active(c).session.subtitle)
            assertEquals(1, active(c).session.generation)
        }

    @Test
    fun `a subtitle the player cannot parse is dropped before any transcode`() =
        runTest {
            api.probe = { probe(playMethod = "direct").copy(subtitles = listOf(track(4, "subrip", "eng"))) }
            api.sidecars = { listOf(SidecarSubtitle(7, "Movie.en.srt", "en", "srt")) }
            val c = controller()
            c.start()
            advanceUntilIdle()
            val side = active(c).tracks.subtitles.first { it.kind == SubtitleKind.SIDECAR }
            c.selectSubtitle(side)
            advanceUntilIdle()
            assertSideLoaded(side, active(c).session.subtitle)
            val gen = active(c).session.generation
            c.onError(PlaybackFailure.DECODER)
            assertEquals(PlayMode.DIRECT, active(c).session.mode) // no HLS fallback for a bad subtitle
            assertNull(active(c).session.subtitle)
            assertEquals(gen + 1, active(c).session.generation)
            assertEquals(SubtitleStatus.FAILED, active(c).tracks.subtitleStatus)
            advanceUntilIdle()
            assertEquals(TrackMenu.OFF, kv.map["player.sub.$H1.1"])
            c.onError(PlaybackFailure.DECODER) // now it really is the video
            assertEquals(PlayMode.HLS, active(c).session.mode)
        }

    @Test
    fun `picking the failed subtitle again retries it`() =
        runTest {
            var fail = true
            api.subtitle = { if (fail) throw ApiException.Http(502, null, null) else "WEBVTT\n" }
            api.probe = { probe(playMethod = "transcode").copy(subtitles = listOf(track(4, "subrip", "eng"))) }
            val c = controller()
            c.start()
            advanceUntilIdle()
            val sub = active(c).tracks.subtitles.single()
            c.selectSubtitle(sub)
            advanceUntilIdle()
            assertEquals(SubtitleStatus.FAILED, active(c).tracks.subtitleStatus)
            fail = false
            c.selectSubtitle(sub)
            advanceUntilIdle()
            assertSideLoaded(sub, active(c).session.subtitle)
            c.selectSubtitle(sub) // loaded now: nothing to do
            assertEquals(2, active(c).session.generation)
        }

    @Test
    fun `a restored play lists the sidecars again after re-activating and probes once first`() =
        runTest {
            var active = false
            var probes = 0
            api.activate = { active = true }
            api.probe = {
                probes++
                if (!active) throw ApiException.Http(502, null, null) else probe(playMethod = "direct")
            }
            api.sidecars =
                { if (active) listOf(SidecarSubtitle(7, "Movie.en.srt", "en", "srt")) else throw ApiException.Http(404, null, null) }
            val c = controller(req = request.copy(restored = true))
            c.start()
            advanceUntilIdle()
            assertEquals(2, probes) // one failed attempt (no transient backoff), then the real one
            assertTrue(active(c).tracks.subtitles.any { it.kind == SubtitleKind.SIDECAR })
        }

    @Test
    fun `a failed heartbeat waits for the next interval and a 403 stops them`() =
        runTest {
            api.save = { throw ApiException.Http(500, null, null) }
            val c = controller()
            c.start()
            advanceUntilIdle()
            for (s in 31..40) {
                c.onProgress(s * 1000L, 600_000, playing = true)
                advanceTimeBy(1000)
                runCurrent()
            }
            assertEquals(1, api.calls.count { it == "save" }) // not one per tick
            api.save = { throw ApiException.Http(403, null, null) }
            for (s in 41..80) {
                c.onProgress(s * 1000L, 600_000, playing = true)
                advanceTimeBy(1000)
                runCurrent()
            }
            assertEquals(2, api.calls.count { it == "save" }) // the next interval gets a 403 → off
            c.onPaused()
            c.close()
            advanceUntilIdle()
            assertEquals(2, api.calls.count { it == "save" })
        }

    @Test
    fun `close re-sends a heartbeat that failed in flight`() =
        runTest {
            val gate = CompletableDeferred<Unit>()
            var first = true
            api.save = {
                if (first) {
                    first = false
                    gate.await()
                    throw ApiException.Http(502, null, null)
                }
            }
            val c = controller()
            c.start()
            advanceUntilIdle()
            c.onProgress(100_000, 600_000, playing = false)
            c.onPaused()
            runCurrent()
            c.close()
            gate.complete(Unit)
            advanceUntilIdle()
            assertEquals(listOf(100.0 to 600.0), api.saved)
        }

    @Test
    fun `a native track change keeps a pending recovery reload`() =
        runTest {
            api.probe = { probe(playMethod = "direct").copy(audio = listOf(track(1), track(2))) }
            val c = controller()
            c.start()
            advanceUntilIdle()
            c.onError(PlaybackFailure.NETWORK)
            c.selectAudio(active(c).tracks.audio[1]) // native: publishes only
            assertEquals(1, active(c).session.generation)
            advanceUntilIdle()
            assertEquals(2, active(c).session.generation) // the player still recovers
            assertEquals(1, active(c).tracks.nativeAudioOrdinal)
        }

    @Test
    fun `probe gives up after the last transient attempt`() =
        runTest {
            api.probe = { throw ApiException.Http(503, null, null) }
            val c = controller()
            c.start()
            advanceUntilIdle()
            assertIs<PlayerState.Failed>(c.state.value)
            assertEquals(3, api.calls.count { it.startsWith("probe:") })
        }

    @Test
    fun `a heartbeat in flight is not doubled`() =
        runTest {
            val gate = CompletableDeferred<Unit>()
            api.save = { gate.await() }
            val c = controller(PlayerConfig(progressIntervalMs = 1, retryDelayMs = 10))
            c.start()
            advanceUntilIdle()
            c.onProgress(40_000, 0, playing = true)
            runCurrent()
            testScheduler.advanceTimeBy(5)
            c.onProgress(50_000, 0, playing = true)
            gate.complete(Unit)
            advanceUntilIdle()
            assertEquals(1, api.calls.count { it == "save" })
        }

    @Test
    fun `HLS audio groups that do not match the probe are picked by label`() =
        runTest {
            api.probe = { probe(playMethod = "transcode").copy(audio = listOf(track(1), track(2), track(3))) }
            val c = controller()
            c.start()
            advanceUntilIdle()
            c.onTracksAvailable(2) // two renditions share a NAME: Media3 merged them
            assertTrue(active(c).tracks.nativeAudioByLabel)
            c.selectAudio(active(c).tracks.audio[2])
            assertEquals(1, active(c).session.generation) // no useless ?audio= reload
            assertTrue(active(c).tracks.nativeAudioByLabel)
            assertNull(active(c).tracks.nativeAudioOrdinal)
        }

    @Test
    fun `a single HLS rendition switches by reloading with audio`() =
        runTest {
            api.probe = { probe(playMethod = "transcode").copy(audio = listOf(track(1), track(2))) }
            val c = controller()
            c.start()
            advanceUntilIdle()
            c.onTracksAvailable(1)
            c.selectAudio(active(c).tracks.audio[1])
            assertEquals(2, active(c).session.generation)
            assertTrue(active(c).session.mediaUrl.contains("audio=2"))
        }

    @Test
    fun `playback ids are 32 hex chars`() {
        val id = PlaybackIdGenerator.next()
        assertTrue(Regex("[0-9a-f]{32}").matches(id))
        assertTrue(id != PlaybackIdGenerator.next())
    }
}
