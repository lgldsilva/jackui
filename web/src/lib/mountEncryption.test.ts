import { describe, expect, it } from 'vitest'
import { encryptToggleState } from './mountEncryption'

describe('encryptToggleState', () => {
  it('locks a persisted encrypted mount on, whatever the key state', () => {
    for (const canEncrypt of [true, false]) {
      expect(encryptToggleState({ checked: true, lockedOn: true, canEncrypt }))
        .toEqual({ checked: true, disabled: true, hint: 'locked' })
      // Even a stale unchecked value cannot show a locked mount as off.
      expect(encryptToggleState({ checked: false, lockedOn: true, canEncrypt }).checked).toBe(true)
    }
  })
  it('warns that an unsaved ON is irreversible but still lets it be undone', () => {
    expect(encryptToggleState({ checked: true, lockedOn: false, canEncrypt: true }))
      .toEqual({ checked: true, disabled: false, hint: 'irreversible' })
    expect(encryptToggleState({ checked: true, lockedOn: false, canEncrypt: false }).disabled).toBe(false)
  })
  it('refuses turning ON without a master key', () => {
    expect(encryptToggleState({ checked: false, lockedOn: false, canEncrypt: false }))
      .toEqual({ checked: false, disabled: true, hint: 'no_key' })
  })
  it('is a plain enabled switch when off and the node can encrypt', () => {
    expect(encryptToggleState({ checked: false, lockedOn: false, canEncrypt: true }))
      .toEqual({ checked: false, disabled: false, hint: null })
  })
})
