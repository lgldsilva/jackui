import tseslint from 'typescript-eslint'
import sonarjs from 'eslint-plugin-sonarjs'
import reactHooks from 'eslint-plugin-react-hooks'
import jsxA11y from 'eslint-plugin-jsx-a11y'

// Baseline (auditoria 2026-07): arquivos que já violavam cognitive-complexity>15
// quando o gate nasceu. Neles a regra fica em 'warn' até serem fatiados
// (issues #416/#417) — NÃO adicione arquivos novos a esta lista; refatore.
const legacyComplexity = [
  'src/components/AddTorrentModal.tsx',
  'src/components/MoveFolderModal.tsx',
  'src/components/PlayerProvider.tsx',
  'src/components/ResultCard.tsx',
  'src/components/StreamCacheCard.tsx',
  'src/components/player/VideoPlayerElement.tsx',
  'src/lib/seriesGroup.ts',
  'src/lib/useFilteredResults.ts',
  'src/pages/SearchPage.tsx',
]

export default tseslint.config(
  { ignores: ['dist/**', 'node_modules/**'] },
  // Há eslint-disable herdados de tooling antigo (react-hooks etc.) cujos plugins
  // não estão carregados aqui — sem isto viram falso "Unused directive".
  { linterOptions: { reportUnusedDisableDirectives: 'off' } },
  {
    files: ['src/**/*.{ts,tsx}'],
    languageOptions: { parser: tseslint.parser },
    plugins: { sonarjs, 'react-hooks': reactHooks, 'jsx-a11y': jsxA11y },
    rules: {
      ...jsxA11y.flatConfigs.recommended.rules,
      // ratchet a11y — promover a error conforme as violações são corrigidas.
      // Estas três regras flagram padrões deliberados e já acessíveis:
      // - no-autofocus (10 ocorrências): autofoco em inputs de busca/login e em
      //   modais que já têm focus trap (useDialogFocus) — UX intencional.
      // - no-static/noninteractive-element-interactions (3 ocorrências): overlay
      //   "clique-fora-fecha" dos modais; o teclado já fecha via Esc + botão
      //   Close, então o backdrop é affordance extra de ponteiro, não barreira.
      'jsx-a11y/no-autofocus': 'warn',
      'jsx-a11y/no-static-element-interactions': 'warn',
      'jsx-a11y/no-noninteractive-element-interactions': 'warn',
      // Espelha o S3776 do SonarQube (limite 15) que o gate da main aplica —
      // aqui ele quebra JÁ no PR, antes de queimar um ciclo de CI de ~12min.
      'sonarjs/cognitive-complexity': ['error', 15],
      // FE-4: hooks lint back on. rules-of-hooks flags real bugs (conditional
      // hooks), so it is an error. exhaustive-deps stays a warning: each
      // existing finding changes effect timing if "fixed", so they are fixed
      // one at a time with a test — never in bulk. The `lint` script's
      // --max-warnings is the ratchet: it is the warning total measured when
      // this was turned on; new warnings fail CI, and the number only goes down.
      'react-hooks/rules-of-hooks': 'error',
      'react-hooks/exhaustive-deps': 'warn',
    },
  },
  // Playwright page smoke (run by `npm run e2e`): same parser and complexity
  // budget as src, without the React/a11y rules that do not apply to specs.
  {
    files: ['e2e/**/*.ts', 'playwright.config.ts'],
    languageOptions: { parser: tseslint.parser },
    plugins: { sonarjs },
    rules: { 'sonarjs/cognitive-complexity': ['error', 15] },
  },
  {
    files: legacyComplexity,
    rules: { 'sonarjs/cognitive-complexity': ['warn', 15] },
  },
)
