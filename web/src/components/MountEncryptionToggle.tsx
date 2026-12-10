import { useId } from 'react'
import { useTranslation } from 'react-i18next'
import { KeyRound, Lock, ShieldAlert } from 'lucide-react'
import { encryptToggleState, EncryptHint } from '../lib/mountEncryption'

const HINT_KEYS: Record<Exclude<EncryptHint, null>, string> = {
  locked: 'mounts.encrypt_locked',
  no_key: 'mounts.encrypt_no_key',
  irreversible: 'mounts.encrypt_irreversible',
}

// MountEncryptionToggle is the per-mount "encrypt at rest" switch on the admin
// mounts card. State rules live in lib/mountEncryption (pure, unit-tested).
export default function MountEncryptionToggle({ checked, lockedOn, canEncrypt, onChange }: Readonly<{
  checked: boolean
  lockedOn: boolean
  canEncrypt: boolean
  onChange: (next: boolean) => void
}>) {
  const { t } = useTranslation()
  const id = useId()
  const state = encryptToggleState({ checked, lockedOn, canEncrypt })
  const hintId = `${id}-hint`
  return (
    <div className="flex flex-col gap-1">
      <label htmlFor={id} className="flex items-center gap-2 text-xs text-text-secondary">
        <input
          id={id}
          type="checkbox"
          role="switch"
          checked={state.checked}
          disabled={state.disabled}
          aria-describedby={state.hint ? hintId : undefined}
          onChange={(e) => onChange(e.target.checked)}
          className="accent-blue-500"
        />
        {state.hint === 'locked' && <Lock className="w-3.5 h-3.5 text-blue-400" aria-hidden="true" />}
        {t('mounts.encrypt_label')}
      </label>
      <p className="text-[11px] text-text-muted">{t('mounts.encrypt_note')}</p>
      {state.hint && (
        <p id={hintId} className={`flex items-center gap-1 text-[11px] ${state.hint === 'irreversible' ? 'text-amber-400' : 'text-text-muted'}`}>
          {state.hint === 'irreversible' && <ShieldAlert className="w-3.5 h-3.5" aria-hidden="true" />}
          {t(HINT_KEYS[state.hint])}
        </p>
      )}
      {state.hint === 'irreversible' && (
        <p role="note" className="flex items-start gap-1 text-[11px] text-amber-300">
          <KeyRound className="w-3.5 h-3.5 mt-px flex-shrink-0" aria-hidden="true" />
          {t('mounts.encrypt_backup_warning')}
        </p>
      )}
    </div>
  )
}
