const TOKEN = /\\[^]|\[(?:\\[^]|[^\]\\])*\]|\(\?(?:[:=!]|<[=!]|<\w+>)|\{\d+(?:,\d*)?\}|[^]/g
const QUANTIFIER = /^(?:[*+?]|\{\d.*\})$/
const OPEN_ENDED = /^(?:[*+]|\{\d+,\d*\})$/
const BACK_REFERENCE = /^\\[1-9k]$/
const MAX_QUANTIFIERS = 10
const MAX_OPEN_ENDED = 4

type Scan = {
  /** Whether the content of each open group can match in several ways. */
  groups: boolean[]
  /** The item a quantifier would apply to, and the one repeated just before. */
  atom: string; atomVaries: boolean; repeated: string
  quantifiers: number; openEnded: number
}

/** Whether repeating the current item is where the time could explode. */
function repeats(s: Scan, token: string): boolean {
  if (!s.atom) return false // the lazy "?" of the quantifier before
  if (token !== '?' && s.atomVaries) return true
  if (OPEN_ENDED.test(token)) {
    if (s.repeated === s.atom) return true
    s.repeated = s.atom
    s.openEnded++
  }
  s.quantifiers++
  s.groups[s.groups.length - 1] = true
  s.atom = ''
  return s.openEnded > MAX_OPEN_ENDED || s.quantifiers > MAX_QUANTIFIERS
}

function read(s: Scan, token: string) {
  const structural = token.startsWith('(') || token === ')' || token === '|'
  if (structural || s.atom) s.repeated = ''
  s.atom = token.startsWith('(') || token === '|' ? '' : token
  s.atomVaries = false
  if (token.startsWith('(')) s.groups.push(false)
  if (token === '|') s.groups[s.groups.length - 1] = true
  if (token === ')') {
    s.atomVaries = s.groups.pop()!
    s.groups[s.groups.length - 1] ||= s.atomVaries
  }
}

/** Whether a VALID pattern could take exponential (or a high polynomial) time:
 * the browser's engine backtracks, cannot be interrupted and would freeze the
 * page. Refuses more than needed: a repeated group whose content varies, the
 * same item repeated twice in a row, back references, too many repetitions. */
export function isRisky(pattern: string): boolean {
  const scan: Scan = { groups: [false], atom: '', atomVaries: false, repeated: '', quantifiers: 0, openEnded: 0 }
  return (pattern.match(TOKEN) ?? []).some(token => {
    if (QUANTIFIER.test(token)) return repeats(scan, token)
    read(scan, token)
    return BACK_REFERENCE.test(token)
  })
}
