# Plano: indicar o melhor torrent e conferir a legenda

Continua o `PLANO_CHAT_V2.md`. Regra geral: **regras decidem o que é verificável; a IA só opina no que elas
não resolvem; na dúvida, dizer a dúvida.** Nada é baixado, trocado ou apagado sem a pessoa confirmar.

## O que já existe
- Qualidade, dublagem e seeds por resultado (`internal/parser`, `chatRank.ts` na v2).
- Seleção de arquivos: vídeos e tudo acima de 10 MB (`torrentSelect.ts`), sem olhar qual foi pedido. Sem a lista
  de arquivos, o servidor pega o maior vídeo; o cliente externo recebe o torrent inteiro.
- Legenda: busca por `moviehash`, título, IMDb e episódio no OpenSubtitles, legendas do torrent (`pickSidecar`) e do
  vídeo, ajuste manual de tempo. Ninguém lê o conteúdo: idioma e episódio vêm dos metadados e do nome.
- A busca por `moviehash` ordena por downloads e **não diz se a legenda escolhida casou** com o hash.

**Depende de:** chat v2, partes 1 a 3 (seções "Serve/Incerto/Outros" e intenção) e do provedor exclusivo do chat (PR #560,
`JACKUI_CHAT_AI_*`). Sem essas variáveis, o chat comum segue usando a cadeia geral; **as opiniões da IA deste plano não**: elas têm
condição própria e só existem com o provedor exclusivo válido, mesmo que o chat esteja funcionando.

## Parte A: torrent e arquivos
### A1. Arquivos do pedido (primeira entrega)
O cartão do chat entrega ao `DownloadModal` o resultado **e a intenção** (tipo, temporada, episódio). Só nesse caso:
- pedido de episódio: marca o episódio (inclusive o duplo que o contém) e as legendas inequivocamente dele; desmarca os
  outros, extras e amostras. Pedido de temporada: os episódios dela. Filme: o filme, sem extras;
- mostra quantos arquivos e o tamanho; a pessoa muda antes de confirmar;
- **sem a lista de arquivos, não confirma** um pedido de episódio, temporada ou filme específico: "Tentar de novo" ou "Baixar o torrent
  inteiro", escolha explícita. Nunca o índice automático do servidor;
- nenhum ou mais de um candidato: nada marcado, com o motivo;
- cliente externo: avisa que ele recebe o torrent inteiro, antes de confirmar.
Trocar de resultado refaz a seleção. As outras entradas do modal continuam como hoje. Usa os extratores de `chatEpisodes.ts`.

### A2. Selo "Indicado"
O primeiro da ordem em "Serve", com os motivos ("1080p, dublado, 38 seeds"). Sem selo se não há "Serve", seed atual, ou
se o pedido não foi atendido por inteiro. Só entra depois da prova da v2 (36 de 40, zero título ou episódio errado).

### A3. Opinião da IA no "Incerto" (opcional)
Quando nada está em "Serve", um botão envia até 10 nomes de lançamento. Resposta fechada: índice, `serve|nao_serve|nao_sei` e motivo de
lista fixa. Nunca promove "Outros" nem dá o selo; aparece como "opinião da IA".

## Parte B: conferir a legenda
Três avaliações **independentes**, cada uma podendo ser "não deu para saber". Não existe um "confere" geral.

| Avaliação | Respostas | Evidência |
|---|---|---|
| Idioma | é / não é / não sei | palavras frequentes de pt, en e es no texto; pt-BR ou pt-PT só com sinal claro |
| Vídeo | sinal de outro / não sei | episódio diferente no nome ou nos metadados. Duração incompatível é só **suspeita** |
| Tempo | parece alinhada / deslocada em N s / não sei | faixa de texto **embutida no próprio vídeo** |

- **Tempo:** a referência é só a faixa embutida, não forçada. Outra legenda externa não serve: as duas podem ser da mesma edição
  errada. Exige um mínimo de falas e correspondências espalhadas por começo, meio e fim (abertura igual não basta);
  a comparação tolera falas agrupadas ou divididas e estima um deslocamento constante. Não alinhou, cena a mais ou
  velocidade diferente: "não sei". **Falha de alinhamento nunca vira "outro vídeo".**
- `moviehash` só vale como evidência quando a resposta disser que **aquela** legenda casou (campo a preservar), e nunca dispensa idioma
  nem tempo. Duração zero é desconhecida; créditos passando do fim por segundos não contam.
- **Quando:** só a legenda **já obtida** (automática ou escolhida). Nas outras da lista, metadados e um botão "Conferir esta
  legenda", que diz gastar um download quando não está em cache. A automática segue com no máximo um download por ciclo.
  Legenda de torrent só com o arquivo já completo no disco.
- **Efeito:** só avisa e sugere. A automática deixa de escolher uma apenas com "idioma: não é" ou episódio diferente; não baixa outra por
  isso. O ajuste é um botão que aplica o **oposto** do desvio (atrasada 2,5 s → −2,5 s).
- **Corrida:** o resultado pertence à reprodução, ao arquivo e à legenda analisados; reaproveita as proteções de `useSubtitles.ts`. Depois de
  escolha ou ajuste manual, resultado atrasado não muda nada.
- **IA (opcional, só se medir ganho):** 20 falas, título, ano, episódio e sinopse → `combina|nao_combina|nao_sei`, mostrado como opinião.

## Privacidade
Nomes de lançamento e falas passariam à IA em A3 e na opinião sobre a legenda, o que a v1 promete não fazer. Por isso: só com o provedor
exclusivo do chat, sem outro destino em nenhuma falha; só quando a pessoa pede; aviso novo e aceite versionado; desligado no
modo anônimo e para itens ocultos. Nunca vão: caminho, magnet, hash, usuário ou lista do acervo. Nome e fala são texto
hostil: vão como dado e a resposta fechada é validada. Teste com provedores falsos: nada chega ao destino errado, inclusive
após troca de conta, de modo ou ocultação; e, com a cadeia geral disponível e sem provedor exclusivo, o chat comum funciona,
as opiniões ficam indisponíveis e a cadeia geral recebe zero nomes e zero falas.

## Custos e limites
As opiniões da IA entram no limite do chat (10 por minuto, 200 por dia). A conferência lê no máximo 2 MB por legenda, com cache pelo
hash do texto mais o do arquivo.

## Ordem
1. A1, episódio no download interno. 2. A2, após a prova da v2. 3. Idioma e episódio da legenda obtida. 4. Tempo.
5. Opiniões da IA, se os números das anteriores mostrarem o que ainda falta.

## Provas
- **A1:** confere os **índices enviados** para download: pacote de temporada, episódio duplo, filme com extras, coleção (também com
  falha de metadados), metadados que demoram ou falham, troca de resultado, cliente externo; e que as outras entradas do modal não mudam.
- **Legenda:** 40 pares reais e independentes (traduções diferentes, abertura igual em episódios seguidos, versão estendida, só
  forçadas, outra edição) mais os sintéticos. Mede-se acerto, rejeição indevida e **proporção conclusiva**: responder sempre
  "não sei" reprova. Metas: zero "não é"/"outro" errado, zero "alinhada" errada, 70% conclusivos no idioma e 50% no tempo.
  Para **idioma e episódio, medidos separadamente**, pelo menos um terço dos casos de cada avaliação deve ser
  negativo e pelo menos 80% dos negativos de cada uma devem ser apontados. Responder sempre "é" ou sempre "não sei" reprova.
  **Status atual:** a meta com 40 pares reais independentes **segue pendente**. Os testes existentes em
  `internal/subtitles/check_test.go` cobrem apenas exemplos sintéticos (incluindo diálogos originais de várias falas
  para mistura de idiomas, música, nomes próprios, faixas forçadas, variantes regionais e numeração absoluta).
- **Tempo:** confere o horário final **exibido** depois do ajuste, com tolerância de 0,3 s.
- **IA de verdade:** 30 casos cada que as regras deixaram em dúvida: zero erro afirmado como certo e pelo menos metade
  resolvida corretamente. Sem esse ganho, a opinião não entra.

## Depois, se valer
Traduzir legenda quando não há em português; "o que ver hoje" a partir do acervo; explicar em palavras por que um
download parou. Cada um com plano próprio.
