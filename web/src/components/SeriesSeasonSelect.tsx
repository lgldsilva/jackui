import { useTranslation } from 'react-i18next'

type Props = {
  readonly seasons: readonly (readonly [season: number, count: number])[]
  readonly value: number | undefined
  readonly onChange: (season: number | undefined) => void
  readonly disabled?: boolean
}

export default function SeriesSeasonSelect({ seasons, value, onChange, disabled }: Props) {
  const { t } = useTranslation()
  return <label className="block text-sm font-medium">{t('seriesDownload.seasonLabel')}
    <select className="input-field mt-1.5" disabled={disabled} value={value ?? ''} onChange={e => onChange(e.target.value ? Number(e.target.value) : undefined)}>
      <option value="">{t('seriesDownload.allSeasons')}</option>
      {seasons.map(([season, count]) => <option key={season} value={season}>{t('seriesDownload.season', { season, count })}</option>)}
    </select>
  </label>
}
