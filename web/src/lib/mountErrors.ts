import { errMessage } from './errMessage'

// Machine codes PUT /api/mounts returns for the encryption toggle
// (specs/001-encrypted-mounts/contracts/api.md). Mapped to translated copy;
// any other failure keeps the backend's own message.
const MOUNT_ERROR_KEYS: Record<string, string> = {
  encrypt_requires_master_key: 'mounts.err_encrypt_requires_master_key',
  encrypt_disable_blocked: 'mounts.err_encrypt_disable_blocked',
}

// errorCode reads the `code` member of the JSON error envelope off an axios error.
export function errorCode(err: unknown): string | undefined {
  const code = (err as { response?: { data?: { code?: unknown } } })?.response?.data?.code
  return typeof code === 'string' && code ? code : undefined
}

// mountSaveErrorMessage turns a failed mounts save into user-facing text.
export function mountSaveErrorMessage(err: unknown, t: (key: string) => string): string {
  const code = errorCode(err)
  const key = code ? MOUNT_ERROR_KEYS[code] : undefined
  return key ? t(key) : errMessage(err)
}
