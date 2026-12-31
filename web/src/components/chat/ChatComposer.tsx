import { useTranslation } from 'react-i18next'
import { Send, Square } from 'lucide-react'
import { MAX_CHAT_MESSAGE_LEN } from '../../lib/chat'

type ChatComposerProps = {
  readonly value: string
  readonly onChange: (next: string) => void
  readonly onSubmit: () => void
  readonly onStop: () => void
  readonly busy: boolean
  readonly disabled: boolean
}

export default function ChatComposer({
  value,
  onChange,
  onSubmit,
  onStop,
  busy,
  disabled,
}: ChatComposerProps) {
  const { t } = useTranslation()
  const trimmedLen = value.trim().length
  const canSend = !disabled && !busy && trimmedLen >= 1 && trimmedLen <= MAX_CHAT_MESSAGE_LEN

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault()
    if (canSend) onSubmit()
  }

  return (
    <form
      onSubmit={handleSubmit}
      className="sticky bottom-0 z-20 border-t border-default bg-surface/95 backdrop-blur px-3 py-3 sm:px-6 safe-bottom"
    >
      <div className="max-w-3xl mx-auto flex flex-col gap-1.5">
        <div className="flex gap-2 items-center">
          <label htmlFor="chat-message-input" className="sr-only">
            {t('chat.composer.label')}
          </label>
          <input
            id="chat-message-input"
            type="text"
            value={value}
            maxLength={MAX_CHAT_MESSAGE_LEN}
            onChange={(e) => onChange(e.target.value)}
            placeholder={disabled ? t('chat.composer.placeholderLocked') : t('chat.composer.placeholder')}
            disabled={disabled}
            autoComplete="off"
            className="input-field min-h-[44px] flex-1 min-w-0 disabled:opacity-60"
          />
          {busy ? (
            <button
              type="button"
              onClick={onStop}
              className="min-h-[44px] min-w-[44px] px-4 rounded-lg font-medium flex items-center justify-center gap-2 bg-red-600 text-white hover:bg-red-500 transition-colors"
              aria-label={t('chat.composer.stop')}
            >
              <Square className="w-4 h-4" aria-hidden />
              <span className="hidden sm:inline">{t('chat.composer.stop')}</span>
            </button>
          ) : (
            <button
              type="submit"
              disabled={!canSend}
              className="btn-primary min-h-[44px] min-w-[44px] flex items-center justify-center gap-2 disabled:opacity-50 disabled:cursor-not-allowed"
              aria-label={t('chat.composer.send')}
            >
              <Send className="w-4 h-4" aria-hidden />
              <span className="hidden sm:inline">{t('chat.composer.send')}</span>
            </button>
          )}
        </div>
        {value.length >= MAX_CHAT_MESSAGE_LEN - 80 && (
          <p className="text-xs text-text-muted text-right">
            {value.length}/{MAX_CHAT_MESSAGE_LEN}
          </p>
        )}
      </div>
    </form>
  )
}
