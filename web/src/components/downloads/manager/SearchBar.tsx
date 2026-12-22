import type { ReactNode } from 'react'
import { Plus, Regex, Search as SearchIcon } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { searchFields, type Search, type SearchError, type SearchField } from './search'

type SearchProps = { search: Search; error?: SearchError; change: (s: Partial<Search>) => void }

/** The field and the regex switch are folded on a phone until the search is
 * in use, so the bar keeps its size there. */
function SearchBox({ search, error, change }: Readonly<SearchProps>) {
  const { t } = useTranslation()
  return <div className="dm-search" role="search" data-on={!!search.text || search.regex || search.field !== 'any'}>
    <label><SearchIcon size={15}/><input type="search" placeholder={t('manager.search')} aria-label={t('manager.search')}
      title={search.regex ? undefined : t('manager.find.wildcards')}
      aria-invalid={!!error} aria-describedby={error && 'dm-search-error'}
      value={search.text} onChange={e => change({ text: e.target.value })}/></label>
    <select className="dm-btn dm-search-option" aria-label={t('manager.find.field')} value={search.field}
      onChange={e => change({ field: e.target.value as SearchField })}>
      {searchFields.map(f => <option key={f} value={f}>{t(`manager.find.${f}`)}</option>)}
    </select>
    <button className="dm-btn dm-search-option" aria-pressed={search.regex} aria-label={t('manager.find.regex')} title={t('manager.find.regex')}
      onMouseDown={e => e.preventDefault() /* Safari would blur the search and fold this away */}
      onClick={() => change({ regex: !search.regex })}><Regex size={15}/></button>
  </div>
}

/** Toolbar: new download, selection actions, search, active filters. */
export function SearchBar({ guest, add, actions, chip, clear, ...search }: Readonly<SearchProps & {
  guest: boolean; add: () => void; actions: ReactNode; chip: string; clear: () => void
}>) {
  const { t } = useTranslation()
  return <>
    <div className="dm-bar">
      {!guest && <button className="dm-btn dm-new" onClick={add} aria-label={t('manager.new')}><Plus size={17}/><span>{t('manager.new')}</span></button>}
      {actions}
      <SearchBox {...search}/>
    </div>
    {search.error && <p id="dm-search-error" role="alert" className="dm-search-error">{t(`manager.find.${search.error}`)}</p>}
    {chip && <button className="dm-clear" onClick={clear}>{chip} ×</button>}
  </>
}
