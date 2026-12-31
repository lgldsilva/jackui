import { effectiveSubtitle } from './effectiveSubtitle'
import { Loader2, Subtitles, Maximize2, RotateCcw, AudioLines } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { TorrentInfo, SubtitleCheck, Subtitle, StreamProbe, SidecarSubtitle } from '../../api/client'
import type { AutoSubPick } from './playerHooks'
import { ExternalPlayerMenu } from './ExternalPlayerMenu'
import { subtitleButtonTitle } from './playerFormat'
import { MediaNavButtons } from './PlayerOverlays'
import { EmbeddedTracksPanel } from './EmbeddedTracksPanel'
import { ChaptersPanel, ChapterNavButtons } from './ChaptersPanel'
import { Sheet } from '../Sheet'
import { SubtitlePicker } from './SubtitlePicker'
import { SeekPreviewBar } from './SeekPreviewBar'
import { ToolbarButton } from './ToolbarButton'
import { PlayerStatsLine } from './PlayerStatsLine'
import { PlayerDownloadMenu } from './PlayerDownloadMenu'
import { PlayerSettingsMenu } from './PlayerSettingsMenu'
import { usePopover } from './usePopover'

type PlayerControlsPanelProps = {
  /** "Play on TV" button; renders nothing where the feature is off. */
  readonly castMenu?: React.ReactNode
  readonly info: TorrentInfo
  readonly audioMode: boolean
  readonly currentFile: TorrentInfo['files'][number] | null | undefined
  readonly mediaFileIndices: number[]
  readonly mediaCursor: number
  readonly onPrevMedia: () => void
  readonly onNextMedia: () => void
  readonly hasPrevMedia: boolean
  readonly hasNextMedia: boolean
  readonly currentEp: string | null
  readonly currentTime: number
  readonly duration: number
  readonly bufferedEnd: number
  readonly bufferedRanges: Array<[number, number]>
  readonly subActive: string | null
  readonly subOffset: number
  readonly playbackSpeed: number
  readonly probe: StreamProbe | null
  readonly onSeek: (sec: number) => void
  readonly sidecars: SidecarSubtitle[]
  readonly activeAudioIndex: number | null
  readonly selectAudio: (v: number | null) => void
  readonly seamlessAudioOn: boolean
  readonly forceH264: boolean
  readonly burnSubTrack: number | null
  readonly isTranscoded: boolean
  readonly sidecarIdx: number | null
  readonly embeddedSub: number | null
  readonly subEnabled: boolean
  readonly autoSource: 'hash' | 'title' | 'embedded' | null
  readonly subLoading: boolean
  readonly subtitleLabel: string
  readonly subtitleCheck?: SubtitleCheck | null
  readonly vlcURL: string
  readonly iinaURL?: string
  readonly infuseURL?: string
  // Absolute direct-play HTTP stream URL (?token=, no transcode) — the payload
  // copied by the "Copy URL" entry in the external-player menu.
  readonly directURL: string
  readonly streamURL: string
  readonly serverDownloadLoading: boolean
  readonly serverDownloadSuccess: boolean
  readonly subOpen: boolean
  readonly customSubURL?: string | null
  readonly customSubName: string | null
  readonly subError: string
  readonly subResults: Subtitle[]
  // Virtual auto subtitle (lane W2) + its pipeline-failed hint — pass-through
  // to SubtitlePicker (this component adds no logic).
  readonly autoSub: AutoSubPick | null
  readonly autoFailed: boolean
  readonly formatTime: (s: number) => string
  readonly adjustSubOffset: (delta: number) => void
  readonly resetSubOffset: () => void
  readonly setPlaybackSpeed: (v: number) => void
  readonly clearCustomSub: () => void
  readonly setForceH264: (fn: (prev: boolean) => boolean) => void
  readonly setBurnSubTrack: (v: number | null) => void
  readonly setSidecarIdx: (v: number | null) => void
  readonly setEmbeddedSub: (v: number | null) => void
  readonly setSubActive: (v: string | null) => void
  readonly openSubtitlePanel: () => void
  readonly handleRequestFullscreen: () => void
  readonly handleServerDownload: () => void
  readonly handleLocalDownload: () => void
  readonly localDownloadLoading: boolean
  readonly setSubOpen: (v: boolean) => void
  readonly handleCustomSubtitleUpload: (e: React.ChangeEvent<HTMLInputElement>) => void
  readonly pickSubtitle: (s: Subtitle) => void
}

// Everything below the <video> when expanded, top to bottom:
//   1. seek strip (buffer + torrent progress, hover preview)
//   2. ONE toolbar row: episode/chapter nav + time on the left, icon-only
//      actions on the right (subtitles, audio, ⚙, fullscreen, open in…, ⬇)
//   3. one discreet stats line
// Speed, subtitle sync, embedded tracks, transcode toggles and chapters live in
// the ⚙ menu (popover on desktop, bottom sheet on mobile). Hidden while minimized.
export function PlayerControlsPanel(p: PlayerControlsPanelProps) {
  const { t } = useTranslation()
  const settings = usePopover()
  const { info, audioMode, probe, subOffset } = p
  const chapters = probe?.chapters ?? []
  const hasTracks = !!probe && (probe.audio.length > 0 || probe.subtitles.length > 0)
  const multiAudio = (probe?.audio.length ?? 0) > 1
  const sub = effectiveSubtitle(p)
  const subActive = sub?.kind === 'external' && !sub.auto ? sub.id : null
  const sidecarFormat = sub?.kind === 'sidecar' && p.sidecars.find(s => s.index === sub.id)?.format
  const canSyncSub = !!subActive || sidecarFormat === 'srt' || sidecarFormat === 'vtt'
  return (
    <>
      <div className="px-3 sm:px-4 pt-2.5 pb-1 bg-surface">
        <SeekPreviewBar
          duration={p.duration}
          currentTime={p.currentTime}
          bufferedRanges={p.bufferedRanges}
          torrentProgress={p.currentFile?.progress || 0}
          infoHash={info.infoHash}
          fileIndex={p.currentFile?.index ?? -1}
          formatTime={p.formatTime}
          onSeek={p.onSeek}
        />
      </div>

      <div className="px-2 sm:px-3 py-1 bg-surface border-b border-default flex items-center gap-1 min-w-0">
        {/* Left group shrinks first (overflow-hidden) so the action icons on
            the right never get pushed off a narrow phone screen. */}
        <div className="flex items-center gap-1 min-w-0 overflow-hidden">
        {!audioMode && (
          <MediaNavButtons
            mediaFileIndices={p.mediaFileIndices}
            mediaCursor={p.mediaCursor}
            currentEp={p.currentEp}
            onPrevMedia={p.onPrevMedia}
            onNextMedia={p.onNextMedia}
            hasPrevMedia={p.hasPrevMedia}
            hasNextMedia={p.hasNextMedia}
          />
        )}
        {/* Chapter nav only from sm up: on a phone the row can't fit it next
            to the actions, and the chapter list is in ⚙ anyway. */}
        {!audioMode && chapters.length > 1 && (
          <span className="hidden sm:contents">
            <ChapterNavButtons chapters={chapters} currentTime={p.currentTime} onSeek={p.onSeek} />
          </span>
        )}
        {!audioMode && (
          <span className="text-xs text-text-secondary font-mono tabular-nums flex-shrink-0 px-1 hidden min-[440px]:inline">
            {p.formatTime(p.currentTime)} <span className="text-text-muted">/</span> {p.formatTime(p.duration)}
          </span>
        )}
        </div>

        <div className="ml-auto flex items-center gap-0.5 sm:gap-1 flex-shrink-0">
          {canSyncSub && subOffset !== 0 && (
            <button
              type="button"
              onClick={p.resetSubOffset}
              title={t('player.controls.resetOffset')}
              aria-label={`${t('player.controls.resetOffset')} (${subOffset > 0 ? '+' : ''}${subOffset.toFixed(1)}s)`}
              className="hidden min-[400px]:inline-flex items-center gap-1 text-[11px] font-mono tabular-nums px-2 py-1 rounded-full bg-surface-secondary border border-default text-text-secondary hover:text-text-primary"
            >
              {subOffset > 0 ? '+' : ''}{subOffset.toFixed(1)}s <RotateCcw className="w-3 h-3" />
            </button>
          )}
          <ToolbarButton
            label={`${p.subtitleLabel} — ${subtitleButtonTitle(p.subEnabled, p.autoSource)}`}
            icon={p.subLoading ? <Loader2 className="w-4 h-4 animate-spin" /> : <Subtitles className="w-4 h-4" />}
            active={!!sub}
            activeClass="text-emerald-500 dark:text-emerald-300 bg-emerald-500/15"
            onClick={p.openSubtitlePanel}
            disabled={!p.subEnabled}
          />
          {multiAudio && (
            <ToolbarButton
              label={t('player.settings.audioTracks')}
              icon={<AudioLines className="w-4 h-4" />}
              active={p.activeAudioIndex !== null}
              onClick={() => settings.setOpen(true)}
            />
          )}
          <PlayerSettingsMenu
            pop={settings}
            playbackSpeed={p.playbackSpeed}
            setPlaybackSpeed={p.setPlaybackSpeed}
            subOffset={canSyncSub ? { value: subOffset, adjust: p.adjustSubOffset, reset: p.resetSubOffset } : null}
          >
            {hasTracks && (
              <EmbeddedTracksPanel
                probe={probe}
                sidecars={p.sidecars}
                activeAudioIndex={p.activeAudioIndex}
                selectAudio={p.selectAudio}
                seamlessAudioOn={p.seamlessAudioOn}
                forceH264={p.forceH264}
                burnSubTrack={p.burnSubTrack}
                isTranscoded={p.isTranscoded}
                sidecarIdx={sub?.kind === 'sidecar' ? sub.id : null}
                embeddedSub={sub?.kind === 'embedded' ? sub.id : null}
                setForceH264={p.setForceH264}
                setBurnSubTrack={p.setBurnSubTrack}
                setSidecarIdx={p.setSidecarIdx}
                setEmbeddedSub={p.setEmbeddedSub}
              />
            )}
            {chapters.length > 1 && (
              <ChaptersPanel chapters={chapters} currentTime={p.currentTime} onSeek={p.onSeek} formatTime={p.formatTime} />
            )}
          </PlayerSettingsMenu>
          {!audioMode && (
            <ToolbarButton
              label={t('player.controls.fullscreenTitle')}
              icon={<Maximize2 className="w-4 h-4" />}
              onClick={p.handleRequestFullscreen}
              // <380px the row is full; the native video controls have fullscreen too.
              className="hidden min-[380px]:inline-flex"
            />
          )}
          {p.castMenu}
          {/* External players: VLC/IINA/Infuse + Copy URL, icon-only here. */}
          <ExternalPlayerMenu compact urls={{ vlcURL: p.vlcURL, iinaURL: p.iinaURL ?? '', infuseURL: p.infuseURL ?? '', directURL: p.directURL }} />
          <PlayerDownloadMenu
            infoHash={info.infoHash}
            streamURL={p.streamURL}
            serverDownloadLoading={p.serverDownloadLoading}
            serverDownloadSuccess={p.serverDownloadSuccess}
            handleServerDownload={p.handleServerDownload}
            handleLocalDownload={p.handleLocalDownload}
            localDownloadLoading={p.localDownloadLoading}
          />
        </div>
      </div>

      {p.subtitleCheck && !audioMode && (
        <SubtitleReport check={p.subtitleCheck} active={!!sub} label={p.subtitleLabel} />
      )}
      <PlayerStatsLine
        info={info}
        currentFile={p.currentFile}
        currentTime={p.currentTime}
        duration={p.duration}
        bufferedEnd={p.bufferedEnd}
        formatTime={p.formatTime}
      />

      {/* Subtitle picker — bottom-sheet on mobile (list AND filter reachable,
          which the embedded panel below the fold didn't allow) and centered card
          on desktop. z-[60] to sit above the player modal. */}
      <Sheet
        open={p.subOpen}
        onClose={() => p.setSubOpen(false)}
        title={t('player.subtitles.sheetTitle')}
        icon={<Subtitles className="w-4 h-4 text-blue-400" />}
        zClass="z-[60]"
      >
        <SubtitlePicker
          handleCustomSubtitleUpload={p.handleCustomSubtitleUpload}
          customSubName={p.customSubName}
          clearCustomSub={p.clearCustomSub}
          subLoading={p.subLoading}
          subError={p.subError}
          subResults={p.subResults}
          subActive={subActive}
          pickSubtitle={p.pickSubtitle}
          setSubActive={p.setSubActive}
          autoSub={sub?.kind === 'external' && sub.auto ? p.autoSub : null}
          autoFailed={p.autoFailed}
        />
      </Sheet>
    </>
  )
}

function SubtitleReport({ check, active, label }: Readonly<{ check: SubtitleCheck; active: boolean; label: string }>) {
  const { t } = useTranslation()
  const warn = check.language === 'no' || check.video !== 'unknown'
  return (
    <p role="status" className={`px-3 sm:px-4 py-1 text-xs ${warn ? 'text-amber-500' : 'text-text-secondary'}`}>
      {active ? label : t('player.subtitles.rejected')} · {t(`player.subtitles.language.${check.language}`)} · {t(`player.subtitles.video.${check.video}`)}
    </p>
  )
}
