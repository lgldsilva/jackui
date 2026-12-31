# Plano: chat v2 — achar o torrent certo e conhecer o título

Parte de `PLANO_CHAT.md` (v1, já no projeto). Continua valendo: a IA só interpreta, o JackUI executa,
nada é baixado sem o `DownloadModal`, e nomes de arquivos ou resultados nunca vão ao modelo.

## Problemas da v1
1. `filterSearchResults` só filtra resolução e áudio. Um resultado de outro título, ano ou episódio
   aparece como se servisse, e a pessoa escolhe às cegas entre 10.
2. O título vem da memória do modelo. Título inventado, ano errado ou nome só em português chegam
   direto às fontes.
3. Pedidos como "lançamentos deste mês" não têm intenção própria.

## Etapa 1: conferir e ordenar os resultados (só tela)
`web/src/lib/chatRank.ts`, funções puras.
- **Conferência:** cada grupo passa pela mesma regra do acervo (`libraryFit`), sobre `SearchResult.title`:
  - `yes`: lista principal. `maybe`: seção "Pode não ser o que pediu". `no`: escondido, com a
    contagem e "Mostrar assim mesmo". Se só houver `no`, diz isso; não apresenta como achado.
  - Pacote da temporada quando se pediu um episódio: `maybe` com o rótulo "temporada completa".
- **Ordem** entre os `yes`, por critérios em sequência, não por nota: atende à resolução e ao áudio
  pedidos; não é gravação de cinema (CAM/TS); tem seeds; resolução (sem pedido, 1080p antes de 2160p
  antes de 720p); mais seeds, em faixas (0, 1–4, 5–19, 20+); menor tamanho.
- **"Melhor resultado"** só para o primeiro `yes` com 5 seeds ou mais e que atende a tudo o que foi
  pedido, com os motivos por extenso ("1080p", "dublado", "38 seeds"). Senão, nenhum destaque.
- Os motivos saem dos mesmos critérios que ordenam; não há texto da IA.

## Etapa 2: catálogo (servidor e tela)
- `GET /api/tmdb/titles?q=&year=&kind=`: até 5 candidatos `{tmdbId, kind, title, originalTitle, year,
  overview, posterUrl, voteAverage}`. `GET /api/tmdb/titles/:kind/:id/ids`: `imdbId`, para o link do IMDb,
  pedido só para o título escolhido. Mesma sessão, permissão e limite das rotas TMDB atuais.
- Depois de interpretar `library` ou `search`, a tela consulta o catálogo:
  - um candidato só, ou um cujo título (ou original) e ano são iguais aos pedidos: segue com ele e
    mostra o cartão (pôster, ano, nota, sinopse, link do IMDb);
  - vários plausíveis: pergunta "Qual destes?" com até 4 cartões, e mais "Procurar pelo que escrevi";
  - nenhum, TMDB sem chave ou fora do ar: segue como a v1, avisando que não conferiu o título.
- O título escolhido alimenta busca e conferência: título, original e apelidos da IA. Consulta primeiro
  o título pedido; se não houver nenhum `yes`, tenta uma vez o título original. No máximo 2 buscas.
- **Sugestões:** cada título da IA é conferido no catálogo; o que não existir sai da lista. É assim que
  "o filme do sonho dentro do sonho" chega ao título certo sem confiar na memória do modelo.
- Nota e sinopse vêm do TMDB e são rotuladas assim; nada é lido do site do IMDb.

## Etapa 3: descobrir
- Ação nova `discover` no JSON fechado: `{period: ""|week|month|year, year, genre, kind}`; `genre` só da
  lista de `/api/tmdb/genres`. A tela usa `Trending`/`Discover`, com data de lançamento até hoje.
- Cartões iguais aos de sugestão ("Tenho?", "Procurar").

## Fora da v2
Pesquisa aberta na web, comentário da IA sobre os resultados, baixar sozinho, histórico salvo.

## Privacidade
O TMDB passa a receber o título interpretado, e não a frase. O aviso inicial do chat ganha essa
informação e precisa ser aceito de novo. Modo anônimo e cortina: mesmas regras da v1; nada é gravado
além do cache TMDB atual, que não guarda usuário.

## Provas
- Etapa 1: lista fixa de nomes reais de lançamento, sem dados pessoais, com a resposta esperada para cada pedido; e
  propriedades (a ordem de entrada não muda o resultado; um `no` nunca é o melhor).
- Etapa 2: servidor TMDB falso com homônimos (Duna 1984/2021), refilmagens, séries e filmes de mesmo nome, vazio e
  falha; troca de conta e de modo no meio da pergunta "Qual destes?".
- **IA de verdade:** 40 frases em `scripts/`, fora do CI, rodadas à mão contra os slots gratuitos. Para ligar
  por padrão: 36 de 40 com ação, título, temporada e episódio certos, e nenhum título inventado exibido.

## Ordem
PR 1: etapa 1. PR 2: rotas do catálogo. PR 3: tela do catálogo. PR 4: descobrir. Cada um serve sozinho,
com `JACKUI_CHAT_ENABLED` ainda desligado por padrão e sem migration.
