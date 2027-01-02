# Chat para achar filmes e séries (`/chat`)

A página `/chat` aceita pedidos em linguagem natural e responde com cartões de
ação para o gerenciador de downloads, busca nas fontes e sugestões de títulos.

A IA **apenas interpreta** a frase em um JSON fechado (`POST /api/chat/interpret`);
o navegador consulta o acervo, o TMDB e as fontes pelas rotas normais, com a
sessão e as permissões do usuário. Nenhum nome de arquivo, resultado, magnet,
hash ou caminho é enviado ao provedor de IA durante a interpretação.

## Como ligar

| Variável | Padrão | Efeito |
|---|---|---|
| `JACKUI_CHAT_ENABLED` | desligado | `1`/`true` ativa o recurso no nó |
| `JACKUI_AUTH_ENABLED` | conforme servidor | Precisa estar ligada; sem autenticação o chat fica em 404 |
| `JACKUI_CHAT_AI_BASE_URL` | vazio | Provedor só do chat, compatível com OpenAI (termina em `/v1`) |
| `JACKUI_CHAT_AI_MODEL` | vazio | Modelo desse provedor; obrigatório junto com a URL |
| `JACKUI_CHAT_AI_API_KEY` | vazio | Chave desse provedor, se ele exigir |
| `JACKUI_CHAT_AI_TITLES` | desligado | `1` faz esse provedor também limpar títulos (capas, nomes por IA, categorias, horários), antes da cadeia |

Com provedor próprio, o chat usa **só ele**: sem resposta, dá erro, e o texto nunca
vai para a cadeia de títulos. O contrário é opcional: com `JACKUI_CHAT_AI_TITLES=1`,
os **nomes dos lançamentos** vão primeiro para esse provedor, até 60 por minuto, e para a cadeia se ele falhar. Ao renomear
arquivos locais vão também a pasta atual, o nome do mount e até 25 pastas do destino. URL inválida ou modelo faltando desligam o chat. O
custo é o que esse provedor cobrar.

Sem provedor próprio, além da flag e da autenticação, o nó precisa de ao menos **um slot classificado
como `Free`** na cadeia de IA (`internal/ai`): provedores em `freeTierProviders`
(`ollama`, `groq`), modelos da lista gratuita do Google ou IDs terminados em
`:free` / `-free`. Slots pagos ou de custo desconhecido nunca são chamados.

> A classificação `Free` vem da configuração do JackUI. A cobrança real depende
> do plano da conta no provedor de IA.

Quando qualquer condição falta, `GET /api/auth/config` devolve
`chatEnabled: false`, o menu esconde `/chat` e `POST /api/chat/interpret`
responde `404`. Ao receber `404`, a tela relê `/api/auth/config`.

## Acesso e limites

- Requer usuário autenticado, não convidado, com permissão `search` (quando a
  política de acesso está ativa). Dispositivos pareados seguem a permissão de
  busca.
- Limites por usuário, em memória e por nó (zeram ao reiniciar): **10 pedidos
  por minuto**, **200 por dia** e **1 simultâneo** (`429` com `Retry-After`).
- O chat não espera na fila compartilhada da IA (`tryReserve`). Se todos os
  slots gratuitos estiverem ocupados ou o disjuntor estiver aberto, responde
  `503` sem penalizar o disjuntor por cancelamentos do cliente.
- Prazo total de 20 s por interpretação. Erros brutos do provedor não vão para
  a resposta nem para o log.
- Em implantações com nós edge, a interpretação, a busca e o TMDB rodam no nó
  que atendeu; o gerenciador e a fila seguem o encaminhamento normal ao primário.

## Catálogo (TMDB)

- `POST /api/tmdb/titles` com `{query, year?, kind?}` devolve até 5 candidatos
  (`tmdbId`, `kind`, `title`, `originalTitle`, `year`, `overview`, `posterUrl`,
  `voteAverage`). O título vai no corpo, não na URL, porque o log de acesso
  registra URLs; corpo de até 1 KiB (`413` acima disso, `400` inválido).
- `GET /api/tmdb/titles/:kind/:id/imdb` devolve `{imdbId}`, vazio quando o
  título não tem; falha do TMDB é `502`, nunca um id vazio.
- As duas exigem permissão `search`, enviam ao TMDB o título como digitado (sem
  cortar `1917` ou `Blade Runner 2049`) e têm orçamento por usuário, em memória:
  **8 s por consulta**, **2 simultâneas**, **30 por minuto** (`429` com
  `Retry-After`). Sem chave do TMDB: `503`. Nada do título vai para o log.

## Comportamento da tela

- **Aviso antes do primeiro uso:** explica que o texto digitado vai ao provedor
  de IA e que arquivos/resultados não saem do JackUI. No modo incógnito o aviso
  reaparece porque a mensagem continua indo ao provedor.
- **Gerenciador (`library`):** busca por palavra via `GET /api/downloads/manager/files`
  (`limit=200`), em rodízio entre a palavra principal e aliases até **8 páginas**.
  A comparação na tela normaliza acentos, caixa, separadores (`.`, `_`, `-`) e
  números (algarismo, romano e extenso de 1 a 20), além de ano e `SxxEyy`
  (incluindo episódios duplos e faixas como `S02E03E04` e `S02E03-04`). Dimensões
  (`1920x1080`), metadados técnicos (canais de áudio `2.0`/`5.1`/`7.1`, codecs
  como `H.264`/`x265`/`E-AC-3`/`DTS-X`, `10bit`, resolução, tamanho, `SxxEyy`) e
  números integrantes do título procurado (ex.: `Blade Runner 2049`, `1917`) não
  geram falsos positivos nem descartes. Mostra 10 itens por vez e indica quando a
  busca foi parcial.
- **Erros e contexto:** após uma interpretação válida, a intenção anterior é
  atualizada mesmo que a consulta seguinte falhe. Erros indicam qual etapa
  falhou (IA, acervo ou fontes) e **Tentar de novo** repete apenas a etapa que
  falhou sem chamar a IA outra vez quando ela já respondeu. Iniciar outra busca
  cancela a anterior e remove o cartão de carregamento substituído.
- **Fontes (`search`):** consulta `GET /api/search` (sem SSE). Cada resultado é
  **avaliado antes** de agrupar por `infoHash` (`web/src/lib/chatRank.ts`), para
  a evidência de cada linha sobreviver à junção: o grupo fica com o melhor membro
  compatível (nome, resolução, áudio e o maior nº de seeds das linhas ao vivo);
  linhas do mesmo torrent que se contradizem (outro título, temporada, episódio
  ou ano) deixam o grupo **incerto**. Sem hash (tracker privado, só link), a
  identidade é nome, tamanho, tracker e link. A avaliação reutiliza os
  extratores do acervo (`extractSeasons`, `extractSeasonEpisodes`, `loneEpisodes`,
  `extractYears`, `phraseMatches`, `onlyTitleWords`); a única regex nova é
  `complet[ao|e]`. `libraryFit` e o agrupamento das outras telas não mudam.

  A tela mostra três seções, nesta ordem, e seeds nunca ultrapassam o veredito:

  - **Serve**: o que foi pedido. Episódio marcado (`S02E03`, `E03`,
    `Temporada 2 Episódio 03`, faixas como `S02E03E04` e `S02E03-04`) ou pacote da
    temporada pedida. Diz **temporada completa** só quando o nome diz
    (`Complete`, `Completa`).
  - **Incerto** (com o motivo): pode ser, mas o nome não garante.
  - **Outros** (recolhido, com a contagem e **Mostrar**): outra temporada,
    outro episódio, outro título, outro ano.

  | Pedido | Serve | Incerto | Outros |
  |---|---|---|---|
  | Temporada | pacote da temporada, marcada e sem episódio | nome sem temporada; pacote de várias temporadas que inclui a pedida | episódio avulso; outra temporada |
  | Episódio | episódio marcado | pacote da temporada (deve estar nele); nome sem episódio; número sem a palavra "episódio" dentro da faixa | outro episódio; outra temporada |
  | Só a série | qualquer coisa da série | — | — |

  Ano: filme com ano diferente é **outro**; ano pedido e ausente no nome é
  **incerto**; número que parece ano mas pertence a outro título
  (`Blade.Runner.2049.2017`, ou ano futuro sem ano pedido) é **incerto**. Em série
  o ano do nome pode ser o da temporada: só ano **anterior à estreia** é outro;
  igual ou posterior serve — vira incerto quando o catálogo (parâmetro opcional
  `candidates`, PR 3) mostra outra série de mesmo título com aquele ano, e nome
  sem ano vira incerto quando existe essa outra série. Dublagem: `DUAL` não prova
  português (`DUAL RU-EN` existe); pedido "dublado", `DUAL` sem `DUB` é incerto.
  Resolução e áudio pedidos não escondem nada: quem não atende fica depois, na
  mesma seção.

  Ordem dentro das seções: atende ao pedido (resolução, áudio) → não é cópia de
  cinema (`CAM`, `TS`) → tem seeds atuais → 1080p, 2160p, 720p, resto → faixa de
  seeds (≥20, 5–19, 1–4, 0) → menor tamanho → `infoHash`. O limite de 10 é por
  seção e vem **depois** da ordenação; o que ficou de fora aparece como
  "Mostrando X de Y grupos". Resultado que só o histórico conhece (`cached`, sem
  linha ao vivo) aparece com **visto antes**, sem contar os seeds antigos como
  disponíveis.

  Provas em `chatRank.test.ts`: tabela com 106 nomes reais de release em 20
  pedidos (seção e primeiro lugar esperados, por hash), e as propriedades — a
  ordem de entrada não muda o resultado; nenhum "outro" fica acima de um
  "serve"; nada some sem contagem; nome hostil não trava.

  O botão **Baixar** só aparece com permissão
  `downloads` e apenas abre o `DownloadModal` existente — nada é enfileirado sem
  confirmação.
- **Encontrado ou "pode ser":** se o nome do arquivo, até o ano ou a primeira marca
  técnica, tem palavras fora do título e dos apelidos (`Up in the Air`, `Up - Altas
  Aventuras`), ele aparece em "Pode ser um destes" e o botão das fontes continua.
  Legendas, imagens, `.nfo`, trailers e amostras não contam como o filme. Episódio
  pedido sem temporada vale para qualquer temporada no acervo e S01 nas fontes.
- **Sugestões (`suggest`):** até 6 títulos com pôster via `tmdbMatch` (somente
  com permissão `play`). **Tenho?** só aparece com permissão `downloads`.
- **Assistir:** cada resultado, e a janela de download aberta por ele, toca sem
  baixar antes (permissão `play`). O chat lê a lista de arquivos e abre o filme ou
  o episódio pedido com as mesmas regras do download; em dúvida, mostra a lista.
- **Conversa em memória:** até 50 turnos. Trocar de conta, alternar modo
  incógnito ou alterar a cortina de ocultos cancela requisições em voo e limpa
  toda a conversa, a intenção anterior e o modal aberto.

## Reversão

Desligue `JACKUI_CHAT_ENABLED` (ou remova a variável) e reinicie o nó. Não há
migration de banco de dados.
