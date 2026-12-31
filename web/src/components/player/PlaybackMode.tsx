import type { StreamProbe } from '../../api/stream-types'
import { TV_SELECT_ATTR } from '../../lib/tv/tvNavigation'
import type { TFn } from './playerTypes'
import type { PlaybackPreference } from './playbackPreference'
import { usePlayerMode } from './playerSettings'

type Props = { hls: boolean; mode?: string; encoder?: string; probe?: StreamProbe | null; t: TFn }

function modeLabel({ hls, mode, t }: Props) {
  if (!hls) return t('player.modal.videoOriginal')
  if (mode === 'audio') return t('player.modal.videoConvertedAudio')
  if (mode === 'remux') return 'Remux'
  if (mode === 'gpu' || mode === 'cpu') return mode.toUpperCase()
  return 'HLS'
}

export function PlaybackMode(props: Props) {
  const { value: preference, change } = usePlayerMode()
  const { t, probe } = props
  const resolution = probe?.videoWidth && probe.videoHeight ? `${probe.videoWidth}×${probe.videoHeight}` : ''
  const label = modeLabel(props)
  const details = [label, props.hls && props.mode && props.encoder, probe?.container, probe?.videoCodec, probe?.audioCodec, resolution,
    props.hls && (probe?.reason ?? probe?.transcodeReason)].filter(Boolean).join(' · ')
  return (
    <label title={details} className="relative rounded border border-default px-1.5 py-1 text-xs whitespace-nowrap text-text-secondary focus-within:ring-2">
      {label} ▾
      <select className="absolute inset-0 w-full cursor-pointer opacity-0"
        {...{ [TV_SELECT_ATTR]: 'ok' }}
        aria-label={t('player.modal.videoPreference') + ' · ' + details}
        value={preference}
        onChange={event => change(event.target.value as PlaybackPreference)}>
        <option value="auto">{t('player.modal.videoAutomatic')}</option>
        <option value="direct">{t('player.modal.videoOnlyDirect')}</option>
        <option value="compatibility">{t('player.modal.videoCompatibility')}</option>
      </select>
    </label>
  )
}
