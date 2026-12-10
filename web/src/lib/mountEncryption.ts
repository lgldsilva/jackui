// Pure state for the per-mount "encrypt at rest" toggle (MountEncryptionToggle).
//
// - lockedOn: the mount was encrypted when the card loaded (or after a save).
//   The backend refuses turning it off (409 encrypt_disable_blocked), so the
//   switch is shown on and disabled.
// - canEncrypt: GET /api/enc/status masterKeyConfigured. Without it the switch
//   cannot be turned ON (the backend would answer 400 encrypt_requires_master_key),
//   but an unsaved ON can always be switched back off.
export type EncryptHint = 'locked' | 'no_key' | 'irreversible' | null

export type EncryptToggleInput = {
  checked: boolean
  lockedOn: boolean
  canEncrypt: boolean
}

export function encryptToggleState({ checked, lockedOn, canEncrypt }: EncryptToggleInput): {
  checked: boolean
  disabled: boolean
  hint: EncryptHint
} {
  if (lockedOn) return { checked: true, disabled: true, hint: 'locked' }
  if (checked) return { checked, disabled: false, hint: 'irreversible' }
  if (!canEncrypt) return { checked, disabled: true, hint: 'no_key' }
  return { checked, disabled: false, hint: null }
}
