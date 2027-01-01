import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { MessageSquare, Trash2 } from 'lucide-react'
import NavHeader from '../components/NavHeader'
import DownloadModal from '../components/DownloadModal'
import ChatNotice from '../components/chat/ChatNotice'
import ChatComposer from '../components/chat/ChatComposer'
import ChatPlay from '../components/chat/ChatPlay'
import ChatTurnView from '../components/chat/ChatTurnView'
import { CHAT_EXAMPLES, type ChatDownload } from '../components/chat/types'
import { useChatSession } from '../components/chat/useChatSession'
import { useAuth } from '../auth/AuthContext'
import { usePermissions } from '../auth/permissions'
import { useIncognito } from '../lib/incognito'
import { useRevealHidden } from '../lib/reveal'

export default function ChatPage() {
  const { t } = useTranslation()
  const { user, refreshAuthConfig } = useAuth()
  const { can } = usePermissions()
  const [incognito] = useIncognito()
  const [revealHidden] = useRevealHidden()
  const canDownloads = can('downloads')
  const canSearch = can('search')
  const canPlay = can('play')
  const sessionKey = `${user?.id ?? 'anon'}|${incognito ? '1' : '0'}|${revealHidden ? '1' : '0'}`
  const composerInputRef = useRef<HTMLInputElement | null>(null)
  const focusComposerAfterAcceptRef = useRef(false)

  const chat = useChatSession({
    sessionKey,
    incognito,
    canDownloads,
    canSearch,
    refreshAuthConfig,
  })

  // It belongs to the conversation on screen, like the download window.
  const [playing, setPlaying] = useState<{ target: ChatDownload; session: string } | null>(null)
  const playTarget = playing?.session === sessionKey ? playing.target : null
  const openPlay = (target: ChatDownload) => {
    chat.setDownloadTarget(null)
    setPlaying({ target, session: sessionKey })
  }
  useEffect(() => setPlaying(null), [sessionKey])

  useEffect(() => {
    if (!chat.noticeAccepted || !focusComposerAfterAcceptRef.current) return
    focusComposerAfterAcceptRef.current = false
    composerInputRef.current?.focus()
  }, [chat.noticeAccepted])

  const handleAcceptNotice = () => {
    focusComposerAfterAcceptRef.current = true
    chat.acceptNotice()
  }

  const handleExample = (text: string) => {
    if (!chat.noticeAccepted) return
    void chat.sendExample(text)
  }

  return (
    // The player sits between the conversation and the composer: the room for it goes there, not below.
    <div className="min-h-[calc(100dvh-var(--tab-bar-h,0px))] mb-[calc(-1*var(--mini-player-h,0px))] flex flex-col bg-surface">
      <NavHeader />
      <main id="main-content" tabIndex={-1} className="flex-1 flex flex-col min-w-0">
        <div className="flex-1 w-full max-w-3xl mx-auto px-3 sm:px-6 py-4 sm:py-6 flex flex-col gap-4">
          <div className="flex items-start justify-between gap-3">
            <div className="flex items-center gap-2.5 min-w-0">
              <MessageSquare className="w-6 h-6 text-[var(--accent)] flex-shrink-0" aria-hidden />
              <div className="min-w-0">
                <h1 className="text-xl sm:text-2xl font-bold text-text-primary">{t('chat.title')}</h1>
                <p className="text-xs sm:text-sm text-text-secondary">{t('chat.subtitle')}</p>
              </div>
            </div>
            {chat.turns.length > 0 && (
              <button
                type="button"
                onClick={chat.resetConversation}
                className="btn-secondary min-h-[40px] text-xs inline-flex items-center gap-1.5 whitespace-nowrap"
              >
                <Trash2 className="w-3.5 h-3.5" aria-hidden />
                {t('chat.clear')}
              </button>
            )}
          </div>

          {!chat.noticeAccepted && (
            <ChatNotice incognito={incognito} onAccept={handleAcceptNotice} />
          )}

          {chat.turns.length === 0 && (
            <EmptyExamples disabled={!chat.noticeAccepted} onSelect={handleExample} />
          )}

          <section
            aria-live="polite"
            aria-label={t('chat.conversationLabel')}
            className="flex flex-col gap-3"
          >
            {chat.turns.map((turn) => (
              <ChatTurnView
                key={turn.id}
                turn={turn}
                canDownloads={canDownloads}
                shouldFocus={chat.focusTurnId === turn.id}
                canFocus={chat.canFocusTurn}
                onFocused={chat.clearFocusTurn}
                onExample={handleExample}
                onSearchSources={(intent, resolved) => void chat.runDirectAction({ ...intent, action: 'search' }, intent.title, resolved)}
                onDownload={chat.setDownloadTarget}
                onPlay={canPlay ? openPlay : undefined}
                onCheckLibrary={(s, originYear) => void chat.runDirectAction(chat.intentFromSuggestion('library', s, originYear), s.title)}
                onSearchSuggestion={(s, originYear) => void chat.runDirectAction(chat.intentFromSuggestion('search', s, originYear), s.title)}
                onPick={(turnId, key) => void chat.choosePick(turnId, key)}
                onCancelPick={(turnId) => {
                  if (chat.cancelPick(turnId)) composerInputRef.current?.focus()
                }}
                onRetry={chat.retryTurn}
              />
            ))}
          </section>
          <div className="h-[var(--mini-player-h,0px)] flex-shrink-0" aria-hidden />
        </div>

        <ChatComposer
          value={chat.draft}
          onChange={chat.setDraft}
          onSubmit={() => void chat.sendDraft()}
          onStop={chat.stop}
          busy={chat.busy}
          disabled={!chat.noticeAccepted}
          inputRef={composerInputRef}
        />
      </main>

      {chat.downloadTarget && (
        <DownloadModal
          result={chat.downloadTarget.result}
          chatIntent={chat.downloadTarget.intent}
          onPlay={canPlay && (chat.downloadTarget.result.playable ?? true) ? () => openPlay(chat.downloadTarget!) : undefined}
          onClose={() => chat.setDownloadTarget(null)}
        />
      )}
      {playTarget && (
        <ChatPlay
          target={playTarget}
          onClose={() => setPlaying(null)}
          onDownload={canDownloads ? () => { setPlaying(null); chat.setDownloadTarget(playTarget) } : undefined}
        />
      )}
    </div>
  )
}

function EmptyExamples({
  disabled,
  onSelect,
}: {
  readonly disabled: boolean
  readonly onSelect: (text: string) => void
}) {
  const { t } = useTranslation()
  return (
    <section className="card space-y-3 my-auto">
      <h2 className="text-sm font-semibold text-text-primary">{t('chat.examples.title')}</h2>
      <div className="flex flex-col sm:flex-row sm:flex-wrap gap-2">
        {CHAT_EXAMPLES.map((key) => {
          const text = t(key)
          return (
            <button
              key={key}
              type="button"
              disabled={disabled}
              onClick={() => onSelect(text)}
              className="btn-secondary min-h-[44px] text-sm text-left disabled:opacity-50 disabled:cursor-not-allowed"
            >
              {text}
            </button>
          )
        })}
      </div>
      <p className="text-xs text-text-muted">{t('chat.examples.followUpHint')}</p>
    </section>
  )
}
