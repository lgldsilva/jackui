// copyToClipboard writes text to the clipboard, falling back to a hidden
// <textarea> + execCommand when navigator.clipboard is unavailable (non-HTTPS
// context / old browser).
export async function copyToClipboard(text: string): Promise<void> {
  try {
    await navigator.clipboard.writeText(text)
  } catch {
    const el = document.createElement('textarea')
    el.value = text
    document.body.appendChild(el)
    el.select()
    // execCommand is deprecated, but it's the only copy fallback when
    // navigator.clipboard fails (non-HTTPS context / old browser).
    document.execCommand('copy') // NOSONAR
    el.remove()
  }
}
