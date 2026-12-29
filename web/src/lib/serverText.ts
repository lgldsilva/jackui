import axios from 'axios'
import { errMessage } from './errMessage'

/** The server's own error text when it sent one. */
export function serverText(e: unknown): string {
  const data: unknown = axios.isAxiosError(e) ? e.response?.data : undefined
  const msg = typeof data === 'object' && data !== null ? (data as { error?: unknown }).error : undefined
  return typeof msg === 'string' ? msg : errMessage(e)
}
