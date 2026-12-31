# Plano: indicar o melhor torrent e conferir a legenda

Continua o `PLANO_CHAT_V2.md`. Regra geral: **regras decidem o que é verificável; a IA só opina no que elas
não resolvem; na dúvida, dizer a dúvida.** Nada é baixado, trocado ou apagado sem a pessoa confirmar.

## O que já existe
- Qualidade, dublagem e seeds por resultado (`internal/parser`, `chatRank.ts` na v2).
- Seleção de arquivos: vídeos e tudo acima de 10 MB (`torrentSelect.ts`), sem olhar qual foi pedido.
- Legenda: `moviehash` do OpenSubtitles (casa com o arquivo exato), busca por título, legendas de dentro do
  torrent (`pickSidecar`) e do vídeo. Ninguém lê o conteúdo: idioma e episódio vêm do nome do arquivo.

## Parte A: "Indicado" (torrent e arquivos)
1. **Torrent.** Entre os que estão em "Serve" na v2, o primeiro da ordem ganha o selo "Indicado", com os
   motivos ("1080p, dublado, 38 seeds, 4 GB"). Sem selo quando: nada em "Serve", nenhum seed atual, ou o pedido
   não foi atendido por inteiro. O selo só entra depois da prova da v2 (36 de 40, zero título ou episódio errado).
2. **Arquivos.** No `DownloadModal` aberto pelo chat, marcar só o pedido: o episódio, a temporada ou o filme,
   mais as legendas dele; amostras, extras e trailers desmarcados. Se não houver um arquivo claro, fica como
   hoje, com aviso. A pessoa vê e muda a seleção antes de confirmar.
3. **IA só no "Incerto".** Quando nada está em "Serve", um botão "Pedir opinião da IA" envia até 10 nomes de
   lançamento. Resposta fechada: índice, `serve|nao_serve|nao_sei` e um motivo de lista fixa. Ela pode tirar da dúvida,
   mas nunca promove o que está em "Outros", nunca dá o selo e o resultado aparece como "opinião da IA".

## Parte B: conferir a legenda
Função no servidor que lê o texto da legenda e devolve um veredito com o motivo:
`confere`, `fora_de_tempo` (com o ajuste), `outro_video`, `outro_idioma`, `nao_deu`.

Provas em ordem; para na primeira conclusiva:
1. `moviehash` igual → `confere`.
2. **Idioma pelo texto**, não pelo nome: palavras frequentes de pt, en e es numa amostra; pt-BR e pt-PT só com sinal claro.
3. **Tempo contra outra legenda do próprio vídeo**, de qualquer idioma: compara os horários das falas, sem
   tradução. Alinhou direto → `confere`; alinhou com deslocamento ou velocidade constantes (23,976/25) →
   `fora_de_tempo` com o ajuste; não alinhou → `outro_video`. É a prova mais forte e não usa IA.
4. **Duração:** última fala depois do fim do vídeo → `outro_video`. Terminar muito cedo é só suspeita.
5. **IA, por último, e só para suspeita:** 20 falas espalhadas mais título, ano, episódio e sinopse do TMDB.
   Resposta fechada `combina|nao_combina|nao_sei`. "Combina" não vira `confere`: aparece como "parece ser deste título".

Uso: ao abrir a lista de legendas e ao escolher a automática. O veredito aparece ao lado de cada uma. A automática passa a
preferir `confere` e a recusar `outro_video` e `outro_idioma`. O ajuste de tempo é oferecido por botão e usa o controle
"Adiantar/Atrasar"; diferença de velocidade só é avisada na primeira versão. Cache pelo hash do texto mais o do arquivo.

## Privacidade
Nomes de lançamento e falas passam a ir à IA em A3 e B5, o que a v1 prometia não fazer. Por isso: só com
o provedor próprio do chat (`JACKUI_CHAT_AI_*`), só quando a pessoa pede ou liga a opção, com aviso novo e
aceite versionado; desligado no modo anônimo e para itens ocultos. Nunca vão: caminho, magnet, hash, usuário ou lista
do acervo. Nome de arquivo e fala são texto hostil: vão como dado e a resposta fechada é validada.

## Custos e limites
A3 e B5 entram no limite do chat (10 por minuto, 200 por dia). B lê no máximo 2 MB de legenda; extrair a
legenda de dentro do vídeo é caro em torrent incompleto: só com o arquivo já no disco.

## Ordem
1. B1 a B4 (sem IA; o maior ganho). 2. A2. 3. A1, após a prova da v2. 4. A3 e B5.

## Provas
- **Legenda:** pares sintéticos: mesmo tempo, +2,5 s, 25/23,976, outro episódio da mesma série, versão estendida, outro idioma,
  só falas forçadas, legenda curta, arquivo hostil. Zero `outro_video` como `confere`. Propriedade: deslocar uma
  legenda em N segundos devolve N, com tolerância de 0,1 s.
- **Arquivos:** listas reais de pacotes: temporada, filme com extras, episódio duplo, coleção, só um `.rar`.
- **IA de verdade:** 30 casos cada (A3 e B5), medindo erro afirmado como certo; meta zero.

## Depois, se valer
Traduzir legenda quando não há em português; "o que ver hoje" a partir do acervo; explicar em palavras por que um
download parou. Cada um com plano próprio.
