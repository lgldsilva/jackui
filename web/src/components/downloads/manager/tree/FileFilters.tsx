import { Check, ListFilter, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { formatBytes } from '../../../../lib/format'
import { BarMenu } from './BarMenu'
import { kinds, sizes, stages, toggleKind, type Filters, type Kind } from './fileFilter'

type Props = Readonly<{ filters: Filters; setFilters: (f: Filters) => void }>
type Choice = { key: string; label: string; checked: boolean; count?: number; next: Filters }

function useLabels() {
  const { t } = useTranslation()
  return {
    kind: (k: Kind) => t(`manager.tree.kinds.${k}`),
    stage: (s: string) => t(`manager.tree.stages.${s}`),
    over: (n: number) => t('manager.tree.over', { size: formatBytes(n) }),
  }
}

/** Kinds add up; state and size are one choice each. It stays open. */
export function FiltersMenu({ filters: f, setFilters, counts }: Props & Readonly<{ counts: Record<Kind, number> }>) {
  const { t } = useTranslation()
  const label = useLabels()
  const present = kinds.filter(k => counts[k] > 0 || f.kinds.includes(k))
  const groups: { title: string; role: string; items: Choice[] }[] = [
    { title: t('manager.tree.kind'), role: 'menuitemcheckbox', items: present.map(k => (
      { key: k, label: label.kind(k), count: counts[k], checked: f.kinds.includes(k), next: toggleKind(f, k) })) },
    { title: t('manager.state'), role: 'menuitemradio', items: [undefined, ...stages].map(s => (
      { key: s ?? 'all', label: s ? label.stage(s) : t('manager.tree.anyState'), checked: f.stage === s, next: { ...f, stage: s } })) },
    { title: t('manager.size'), role: 'menuitemradio', items: [undefined, ...sizes].map(n => (
      { key: String(n ?? 0), label: n ? label.over(n) : t('manager.tree.anySize'), checked: f.over === n, next: { ...f, over: n } })) },
  ]
  return <BarMenu className="ft-pick" label={t('manager.tree.filters')} button={<><ListFilter size={14} aria-hidden/>{t('manager.tree.filters')}</>}>{() =>
    groups.map(({ title, role, items }, i) => <div key={title} role="group" aria-label={title}>
      {i > 0 && <hr/>}
      <p role="presentation">{title}</p>
      {items.map(c => <button key={c.key} type="button" role={role} tabIndex={-1} aria-checked={c.checked} onClick={() => setFilters(c.next)}>
        <span>{c.label}{c.count !== undefined && <span className="ft-n"> {c.count.toLocaleString()}</span>}</span>{c.checked && <Check size={14} aria-hidden/>}
      </button>)}
    </div>)}</BarMenu>
}

/** The active filters, each with its way out. */
export function FilterChips({ filters: f, setFilters, clear }: Props & Readonly<{ clear: () => void }>) {
  const { t } = useTranslation()
  const label = useLabels()
  const chips = [
    ...f.kinds.map(k => ({ text: label.kind(k), next: toggleKind(f, k) })),
    ...(f.stage ? [{ text: label.stage(f.stage), next: { ...f, stage: undefined } }] : []),
    ...(f.over ? [{ text: label.over(f.over), next: { ...f, over: undefined } }] : []),
  ]
  if (!chips.length) return null
  return <div className="ft-chips">
    {chips.map(c => <button key={c.text} type="button" className="ft-chip" aria-label={t('manager.tree.dropFilter', { name: c.text })} onClick={() => setFilters(c.next)}>
      {c.text}<X size={12} aria-hidden/>
    </button>)}
    <button type="button" className="ft-clear" onClick={clear}>{t('manager.tree.clearAll')}</button>
  </div>
}
