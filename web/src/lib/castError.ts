import type { TFunction } from 'i18next'
import { errMessage } from './errMessage'

// castError words a refusal of the TV routes, which carry a stable code.
export function castError(err: unknown, t: TFunction): string {
  const code = (err as { response?: { data?: { code?: unknown } } })?.response?.data?.code
  return typeof code === 'string' ? t(`cast.errors.${code}`, { defaultValue: errMessage(err) }) : errMessage(err)
}
