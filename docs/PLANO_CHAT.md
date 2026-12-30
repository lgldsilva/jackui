# Plano: chat para achar filmes e séries (v1)

## Objetivo
Uma página `/chat` em que a pessoa escreve como fala e recebe cartões com ações:
- "tenho Duna 2?" → o que já existe no gerenciador, onde está e em que estado.
- "procura a 2ª temporada de Ruptura em 1080p dublada" → resultados das fontes, já filtrados.
- "me sugere uma ficção científica dos anos 80" → até 6 títulos, cada um com "Tenho?" e "Procurar".
- "e em 4K?" → entende que continua falando do título anterior.

Baixar abre o `DownloadModal` existente, só por clique, com o `SearchResult` escolhido. Nada é
enfileirado, publicado ou enviado a cliente externo antes da confirmação. O modal continua podendo
registrar o torrent para listar os arquivos, como faz hoje.

## Decisão central: a IA interpreta, o JackUI executa
O modelo recebe só o que a pessoa escreveu e a última intenção, e devolve um JSON fechado. Quem
consulta acervo, TMDB e fontes é o navegador, pelas rotas que já existem e com a sessão da pessoa.
- A interpretação nunca envia nomes de arquivos, resultados, magnets, links, hashes ou caminhos.
  Fluxos que a pessoa aciona depois (como o renomeio automático de um download) seguem como hoje.
- Não há laço de ferramentas: um nome malicioso em um torrent não chega ao modelo.
- Permissões, cortina de ocultos e modo anônimo são os das rotas atuais.

Custo aceito: o chat não comenta os resultados ("qual é o melhor?"). Fica para uma v2.

## Fora da v1
IA por usuário, MCP, Drive por usuário, histórico salvo, pesquisa aberta na web, pastas locais, e
qualquer ação que baixe, apague, mova, favorite ou mude configuração sem a tela normal.

## Servidor
`POST /api/chat/interpret` com `{message, previous?}`.
- `message`: 1 a 500 caracteres Unicode depois de aparar. `previous`: os campos da última intenção,
  **sem** `suggestions` nem `aliases`, validados como a resposta do modelo. `middleware.BodyLimit(4096,
  nil)` na rota (excesso → 413, também quando só aparece na leitura: `http.MaxBytesError`); um único objeto JSON; campo desconhecido → 400.
- Resposta `{action, title, aliases, year, kind, season, episode, resolution, audio, suggestions}`:
  - `action`: `library` | `search` | `suggest` | `unknown`
  - `title` até 200 caracteres; `aliases`: até 3 outros nomes (original, português, número por
    extenso), até 100 cada; sem caracteres de controle.
  - `kind`: `movie` | `tv` | `unknown`; `resolution`: `""|720p|1080p|2160p`; `audio`: `""|dubbed|dual`
  - ano 0 ou 1880..atual+5; temporada e episódio 0..999, 0 = ausente; até 6
    `suggestions {title, year, kind}`.
  - Campo opcional inválido vira vazio. `library`/`search` sem título e `suggest` sem sugestão viram
    `unknown`. Nenhum texto livre do modelo é devolvido.
- `internal/ai/interpret.go`: `Client.Interpret`, no molde de `Client.ParseSchedule` e com
  `c.chat(..., true)`, mas parser próprio. JSON inválido ou `action` desconhecida → próximo slot;
  `unknown` válido encerra. Sem slot disponível ou sem resposta válida → erro, nunca vazio.
  - Usa **só slots que o JackUI classifica como `Free`**, sem recorrer a pagos ou de custo desconhecido.
    A classificação vem da configuração; a cobrança real depende da conta no provedor (documentar).
  - Não espera na fila compartilhada do provedor (`ratelimit.go`): uma reserva sem espera
    (`tryReserve`) só ocupa o horário se ele estiver livre agora; ocupado → próximo slot; todos ocupados →
    503 com "tente de novo". Ela substitui a reserva comum nessa chamada (nunca as duas),
    e mensagens canceladas não acumulam reservas futuras.
  - Prazo total de 20 s, preso à requisição. `ctx.Err()` é conferido antes de registrar falha: cancelamento
    ou prazo global não penaliza o disjuntor, que é compartilhado com o resto do sistema.
  - Não dispara `healProvider` nem altera a cadeia.
- Pasta própria `internal/handlers/chat`.
- **Acesso:** grupo `/api` protegido, classificada como `access.Search` em `internal/access/routes.go`.
  Exige autenticação ligada e usuário válido. Convidado continua barrado por `GuestRestrict`;
  dispositivo pareado segue a permissão de busca. Não depende de `access.permissions` existir, porque
  a política pode estar inativa.
- **Limite** por usuário, em memória, por nó: 10 por minuto, 200 por dia, 1 simultânea → 429 com
  `Retry-After`. Conta toda interpretação admitida, inclusive cancelada. A entrada só sai do mapa sem
  janela válida e sem interpretação em andamento.
- **Disponível** só com `JACKUI_CHAT_ENABLED=1` (padrão desligado), autenticação ligada e ao menos um
  slot `Free`; senão 404. `GET /api/auth/config` ganha `chatEnabled`, calculado no próprio nó
  pela cadeia atual (`Client.Slots()`, com cliente nil seguro). Disjuntor aberto é 503, não 404. Ao
  receber 404, a tela relê a configuração.
- Falha → 503 com mensagem fixa (`RespondErrorMessage`). O erro bruto do provedor pode ecoar a
  mensagem: não vai à resposta, ao contexto do Gin nem ao log. A interpretação não registra mensagem,
  `previous` nem resposta. As consultas seguintes seguem o log atual das rotas, que pode conter títulos.
- Sem migration.

## Tela
`web/src/pages/ChatPage.tsx` e `web/src/components/chat/*`; regras da conversa em funções puras em
`web/src/lib/chat.ts`. Rota em `App.tsx` e `routePermission.ts`; menu e acesso direto exigem
`chatEnabled`, sessão não convidada e `can('search')`. Conversa só na memória, até 50 turnos.
- `library`: `fetchManagerFilesPage`. O filtro do servidor é trecho literal, e `Duna Parte Dois` não
  casa com `Duna.Parte.Dois`. Por isso o chat busca por palavra e confere na tela:
  - De `title` e de cada alias sai uma palavra: a mais longa que não seja artigo, número (algarismo,
    romano ou extenso) nem marcador ("parte", "part", "temporada", "season"...); sem nenhuma, o próprio título.
    Palavra com acento gera também a versão sem acento. Repetidas saem.
  - `limit: 200`. Primeiro uma página de cada palavra; depois as que têm `nextCursor`, em rodízio, até
    8 páginas ao todo, com um cursor por palavra.
  - Na tela, compara palavras normalizadas (acento, pontuação, caixa, número/romano/extenso de 1 a 20),
    ano e `SxxEyy`. O ano só exclui um nome que traga outro ano. Remove repetidos por `id`.
  Mostra nome, tamanho, estado, origem (`kind`) e "Abrir em Downloads"; 10 por vez.
  - Vazio: "Não encontrei no gerenciador" + "Procurar nas fontes"; não afirma que a pessoa não tem.
    Se parou no limite de páginas, diz que a procura foi parcial.
- `search`: `GET /api/search` por `searchTorrents` (ganha `signal` opcional), sem SSE. Consulta = título,
  mais `Sxx` ou `SxxEyy`, ou o ano. `groupByInfoHash`; filtra por `quality.resolution` e
  `audioFlags.dub`/`dual`; se nada passar, mostra tudo com aviso. Até 10 grupos; "Buscar na página
  completa" usa `searchHref`, que faz nova busca.
- `suggest`: cartões com pôster por `tmdbMatch`; sem TMDB, só o título. O lote dele é compartilhado com
  outras telas: não é abortado, só se descarta a resposta de um turno já invalidado.
- `unknown`: exemplos do que dá para pedir.
- `usePermissions` por ação: sem `Downloads`, "Tenho?" e "Baixar" somem; sem `Play`, não busca pôster. Acesso
  negado, falha e vazio são mensagens diferentes. Não usa `isDownloaded`/`isFavorited` como posse.
- **Limpeza:** trocar de conta, mudar o modo anônimo (`useIncognito`) ou fechar a cortina
  (`useRevealHidden`) cancela tudo e apaga a conversa, inclusive cartões, intenção e o modal aberto. Novo envio cancela
  o anterior, sair da página cancela tudo, e uma resposta de antes da mudança é descartada antes de disparar a etapa
  seguinte. O histórico de buscas segue a regra atual, inclusive no modo anônimo.
- **Modal:** hoje `resolveTorrentFiles` pode chamar `streamAdd` depois de desmontado, já com a sessão ou o
  modo anônimo seguintes. A espera passa a receber um sinal de cancelamento, e o `streamAdd` só sai se a
  operação ainda vale e a conta e o modo anônimo são os do início. Vale para todas as telas; PR próprio.
  Também revalida depois de `dedupCheck`, antes de enfileirar, com `getActiveTabEpoch` e
  `isSessionEpochCurrent` (`web/src/auth/sessionLock.ts`). Cancelamento não alimenta `metadataPeekCache`.
- Aviso antes do primeiro uso: o que você escreve vai ao provedor de IA; seus arquivos e resultados, não. No
  modo anônimo ele reaparece, porque a mensagem continua indo.
- Textos em pt e en, teclado, `aria-live`, celular.

## Edge
Interpretação, busca e TMDB rodam no nó que atende; o gerenciador e a fila vão ao primário pelo
encaminhamento atual. Os limites são por nó e zeram ao reiniciar.

## Testes
1. Interpretação com provedor falso: cada ação, continuação, prosa, ação inventada, campos fora do limite,
   troca de slot, slot pago nunca chamado, sem slot, prazo; dois cancelamentos não abrem o disjuntor;
   muitos cancelamentos seguidos não acumulam espera para uma chamada normal da IA.
2. Privacidade: sentinela em arquivo, resultado e magnet nunca aparece na chamada de interpretação;
   provedor que ecoa a mensagem no erro não a vaza na resposta nem no log.
3. Acesso, com política ativa e inativa: sem autenticação, convidado, dispositivo, sem `Search`,
   usuário e admin; limites; recurso desligado.
4. Tela: cada cartão; nomes com pontos, números e nomes em inglês; mais de uma página; 403, 429 e 503;
   mudança de conta, de modo anônimo e de cortina no meio de cada etapa; nada enfileirado sem confirmar.
   Modal: troca de conta e de modo anônimo durante a espera dos metadados não chama `streamAdd`.
5. Playwright: `/chat` abre sem erro com o recurso ligado.
6. Teste real com o provedor configurado: os quatro exemplos do objetivo.

## Entrega
PR 1: guarda do modal. PR 2: servidor. PR 3: tela, Playwright e documentação. Cada um com cobertura de 90% no código novo e
revisão independente. Reversão: desligar a variável desativa o chat; a guarda do modal permanece.
