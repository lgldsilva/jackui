export const NUMBER_WORDS: Readonly<Record<string, string>> = {
  i: '1', ii: '2', iii: '3', iv: '4', v: '5',
  vi: '6', vii: '7', viii: '8', ix: '9', x: '10',
  xi: '11', xii: '12', xiii: '13', xiv: '14', xv: '15',
  xvi: '16', xvii: '17', xviii: '18', xix: '19', xx: '20',
  um: '1', uma: '1', dois: '2', duas: '2', tres: '3', quatro: '4', cinco: '5',
  seis: '6', sete: '7', oito: '8', nove: '9', dez: '10',
  onze: '11', doze: '12', treze: '13', quatorze: '14', catorze: '14', quinze: '15',
  dezesseis: '16', dezessete: '17', dezoito: '18', dezenove: '19', vinte: '20',
  one: '1', two: '2', three: '3', four: '4', five: '5',
  six: '6', seven: '7', eight: '8', nine: '9', ten: '10',
  eleven: '11', twelve: '12', thirteen: '13', fourteen: '14', fifteen: '15',
  sixteen: '16', seventeen: '17', eighteen: '18', nineteen: '19', twenty: '20',
}

export const STOP_WORDS: ReadonlySet<string> = new Set([
  'a', 'o', 'as', 'os', 'e', 'de', 'da', 'do', 'das', 'dos', 'em', 'no', 'na', 'nos', 'nas',
  'the', 'an', 'of', 'and', 'in', 'to', 'for', 'on', 'at', 'by', 'with',
  'la', 'le', 'les', 'el', 'los', 'las', 'un', 'una',
])

// Regex keeps both EN/PT release markers in one matcher and avoids literal UI-word false positives in check-i18n.
export const MARKER_RE = /^(?:part[e]?|pt|temporada|season|temp|episodio|episode|ep|capitulo|chapter|volume|vol|filme|movie|serie|series|complete|completa|collection|trilogy)$/

export function stripAccents(value: string): string {
  return value.normalize('NFD').replace(/[\u0300-\u036f]/g, '')
}

function normalizeNumberToken(token: string): string {
  if (/^\d+$/.test(token)) {
    const n = Number(token)
    if (n >= 1 && n <= 20) return String(n)
    return token
  }
  return NUMBER_WORDS[token] ?? token
}

export function normalizeText(value: string): string {
  return stripAccents(value)
    .toLowerCase()
    .replace(/['’]/g, '')
    .replace(/[^a-z0-9]+/g, ' ')
    // The apostrophe left out or turned into a separator: Schindler.s, Don.t, L.A.
    .replace(/(?<=[a-z]) (s|t|re|ve|ll|m)(?= |$)/g, '$1')
    .replace(/(?<=^| )([ld]) (?=[aeiouh])/g, '$1')
    .trim()
}

export function normalizeTokens(value: string): string[] {
  const clean = normalizeText(value)
  if (!clean) return []
  return clean.split(/\s+/).map(normalizeNumberToken)
}
