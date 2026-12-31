# Plano: chat v2 — achar o torrent certo e conhecer o título

Parte de `PLANO_CHAT.md` (v1, já no projeto). Continua valendo: a IA só interpreta, o JackUI executa,
nada é baixado sem o `DownloadModal`, e nomes de arquivos ou resultados nunca vão ao modelo.

## Problemas da v1
1. `filterSearchResults` só filtra resolução e áudio: resultado de outro título, ano ou episódio
   aparece como se servisse, e a pessoa escolhe às cegas entre 10.
2. O título vem da memória do modelo: pode ser inventado, ter o ano errado ou só o nome em português.

Regra geral: na dúvida, **mostrar e dizer a dúvida**; nunca esconder em silêncio nem afirmar.

## PR 1: conferir e ordenar os resultados (só tela)
Funções puras em `web/src/lib/chatRank.ts`. O acervo (`libraryFit`) e o agrupamento das outras telas
não mudam; reaproveitam-se os extratores de `chatEpisodes.ts` e `chatMatch.ts`.

**Avaliar antes de agrupar.** Cada `SearchResult` recebe uma avaliação; só depois se juntam os de mesmo
`infoHash`:
- o grupo guarda a melhor evidência compatível dos membros (título, resolução, dublagem, seeds atuais);
- membros que se contradizem (outro título, temporada ou episódio) rebaixam o grupo para "incerto";
- desempate final estável, pelo `infoHash` ou, sem ele (tracker privado, só com link), por nome, tamanho,
  tracker e link. O limite de 10 vem depois de ordenar.

**Conteúdo**, para séries:

| Pedido | Serve | Incerto | Outro |
|---|---|---|---|
| Temporada | pacote dessa temporada (temporada marcada, sem episódio) | nome sem temporada; pacote de várias que a inclui | episódio avulso (seção "Episódios avulsos"); outra temporada |
| Episódio | o episódio marcado | pacote da temporada ("deve estar neste pacote"); nome sem episódio | outro episódio |
| Só a série | qualquer | — | — |

Só se escreve "temporada completa" se o nome disser isso.

**Ano:** em filme, ano diferente é "outro" e ano ausente, quando se pediu um, é "incerto". Em série, o
ano do nome pode ser o da temporada, e o conhecido é o da estreia:
- anterior à estreia → "outro" (*The Office* de 2005 contra `The.Office.2001.S01E01`);
- igual ou posterior → aceito (`Ruptura.S02E03.2025`, série de 2022), **exceto** se for o ano de estreia de
  outra série de mesmo título entre os candidatos do catálogo → "incerto" (pedida a de 2001, vem 2005);
- ausente → aceito, mas "incerto" quando o catálogo mostrou outra série de mesmo título.

**Apresentação:** "Serve", "Incerto" (com o motivo) e "Outros" (recolhido, com a contagem e "Mostrar").

**Ordem**, por critérios em sequência: atende à resolução e ao áudio pedidos; não é gravação de cinema
(`quality.source`); tem seeds atuais; resolução (sem pedido: 1080p, 2160p, 720p); faixa de seeds
(20+, 5–19, 1–4, 0); menor tamanho.

**Áudio:** `dual` não prova português (`DUAL RU-EN` existe). "Dublado" só com `audioFlags.dub`; `dual` aparece
como "áudio duplo, idioma não informado" e, em pedido de dublado, fica como incerto.
**Seeds:** `/api/search` mistura histórico. O que só vem do histórico é rotulado "visto antes" e não conta
como disponível. A resposta já distingue os dois (`cached`).

**Sem selo de "melhor resultado" nesta versão.** Cada linha mostra os motivos ("1080p", "dublado", "38
seeds"). O selo só entra depois de a ordem provar que acerta (ver Provas).

## PR 2: candidatos do catálogo (servidor)
- `POST /api/tmdb/titles` `{query, year?, kind?}` → até 5 `{tmdbId, kind, title, originalTitle, year, overview,
  posterUrl, voteAverage}`. É POST para o título não ir na URL, que os logs registram. Corpo de até 1 KiB.
- `GET /api/tmdb/titles/:kind/:id/imdb` → `{imdbId}`, vazio quando não há; erro do TMDB é erro, não vazio.
  `fetchImdbID` hoje devolve vazio nos dois casos: extrai-se uma função com erro, e ela continua tolerante.
- Reaproveita `doSearchMulti`, a conversão de resultados e `SearchSeries`. **Não** passa por
  `Match` nem `cleanQuery`, feitos para nome de lançamento, que cortariam `1917` ou `Blade Runner 2049`.
- Permissão `Search` nas duas, declarada em `internal/access/routes.go` (o prefixo TMDB hoje exige `Play`).
- Orçamento: 8 s por consulta, 2 simultâneas e 30 por minuto por usuário → 429. Sem chave → 503.
- Cache só em memória (10 min, 256 entradas), sem usuário. Sem migration. Sem nota do IMDb.

## PR 3: escolher o título (tela)
- Depois de `library` ou `search`, consulta o catálogo. **Segue sozinho** só se houver exatamente um candidato
  cujo título ou título original, normalizado, é igual ao pedido, com o mesmo ano e tipo, se informados.
- Qualquer outra resposta com candidatos, **mesmo um só**: "Qual destes?", até 4 cartões (pôster, ano, tipo,
  sinopse) e "Procurar pelo que escrevi".
- Vazio, sem chave ou fora do ar: segue como a v1 e diz que o título não foi conferido.
- Escolhido o título, a identidade é a do catálogo (título, original, ano, tipo). Um apelido da IA que não
  bate com ela serve só para achar: sozinho, dá no máximo "incerto".
- **No acervo**, o ano do catálogo não substitui o da intenção: "tenho Ruptura S02E03?" continua achando
  `Ruptura.S02E03.2025.mkv` depois de escolhida a série de 2022. O catálogo só acrescenta o título original.
- **Segunda busca**, pelo título original, quando a primeira não tiver nenhum "serve" que atenda a todo o
  pedido e tenha seeds atuais. Só se a consulta for diferente; junta as duas; se falhar, fica a primeira.
- O cartão do escolhido mostra nota e sinopse do TMDB, rotuladas, e o link do IMDb, pedido só nesse momento.
- **Sugestões** continuam hipóteses: "Pode ser um destes". O catálogo acrescenta ano e sinopse para a pessoa
  reconhecer; título que ele não tem sai da lista; catálogo fora do ar mantém a lista com aviso.
  Consulta em lote de até 6, sem buscar IMDb de cada um.
- **Corrida:** a pergunta pendente pertence a um turno e a uma sessão. É consumida uma vez e perde a validade
  com nova mensagem, Parar, Limpar, troca de conta ou de modo e cortina. Cartão antigo fica desabilitado.

## Privacidade
O TMDB passa a receber o título interpretado, não a frase. O aviso do chat explica isso e que as **buscas nas
fontes** seguem o histórico de buscas atual, inclusive o temporário do modo anônimo; a conversa em si não é
salva. O aceite ganha versão: quem aceitou o antigo vê o novo. Teste: o título não aparece em log algum
(texto e JSON) nas rotas novas.

## Fora da v2
Descobrir por período ("lançamentos deste mês"): o cliente atual só conhece ano e popularidade semanal, e
descarta mês e dia; terá plano próprio. Pesquisa aberta na web, comentário da IA sobre resultados, baixar
sozinho, histórico salvo, nota do IMDb.

## Provas
- **PR 1:** pelo menos 60 nomes reais de lançamento em 20 pedidos, com a seção e o primeiro lugar esperados por
  hash (sem hash, por tracker e link), incluindo cada caso dos parágrafos acima, *The Office* 2001/2005 nos dois
  sentidos e `Ruptura.S02E03.2025`. Propriedades: a ordem de entrada não muda o resultado;
  nenhum "outro" fica acima de um "serve"; nada some sem contagem.
- **PR 2:** TMDB falso conferindo a consulta enviada; homônimos (Duna 1984/2021), `1917`, `Blade Runner 2049`,
  vazio, falha, sem chave, limite e permissão.
- **PR 3:** ponta a ponta com IA, TMDB e fontes falsos: da frase ao `SearchResult` entregue ao
  `DownloadModal`, conferido por hash ou por tracker e link, com contagem de chamadas; a pergunta sobre o acervo
  até o arquivo exibido; e as corridas acima.
- **IA de verdade**, à mão, fora do CI: 40 frases contra os slots gratuitos, medindo duas coisas: intenção certa
  (meta 36) e, com resultados gravados, primeiro lugar certo (meta 36, com zero título ou episódio errado
  em "Serve"). Sem isso, o chat não é ligado por padrão e o selo não entra.

Cada PR serve sozinho, com `JACKUI_CHAT_ENABLED` desligado por padrão e sem migration.
