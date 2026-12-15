# JackUI | Plano de permissões, privacidade e experiência de uso

Base conferida em 13/12/2026, `origin/main` em `a4e43dd3` (PR #404). **Plano aprovado, fases 1–5 integradas à `main` (PR #412, `5cc4c7aa`), pendências pós-entrega na branch `feature/access-followups`, ativação pendente.** Os itens abaixo descrevem o estado desejado. A lista de retomada ao fim distingue os rascunhos já presentes.

## Decisões do proprietário

1. Manter os perfis administrador, usuário e convidado. Permitir exceções individuais com as opções Herdar, Permitir e Bloquear.
2. O usuário comum tem uso pessoal completo. O convidado somente assiste ao acervo já disponível e autorizado.
3. Controlar bibliotecas, pastas e subpastas. O dono pode compartilhar a própria pasta com outra conta do JackUI. Administradores gerenciam concessões de armazenamento comum.
4. A administração do servidor fica separada do acesso à vida privada. O suporte exige escolha do titular, justificativa, nova autenticação, 15 minutos de validade e auditoria de cada mídia reproduzida.
5. Gerar prévia de migração por conta. Preservar concessões válidas, aplicar o novo limite do convidado na ativação e bloquear aumentos não revisados. Nenhuma ativação automática em produção.

## Matriz padrão após a ativação

| Operação | Administrador | Usuário | Convidado |
|---|---|---|---|
| Home, busca interna, assistir e retomar mídia autorizada | Sim | Sim | Sim |
| Áudio e legendas do player | Sim | Sim | Sim |
| Busca externa, adicionar torrent ou magnet e iniciar streaming externo | Sim | Sim | Não |
| Criar e gerenciar downloads próprios | Sim | Sim | Não |
| Gerenciar fila global e estatísticas operacionais | Sim | Não | Não |
| Histórico próprio, playlists, favoritos e listas | Sim | Sim | Não |
| Gerenciar arquivos e compartilhar pastas próprias | Sim | Sim | Não |
| Acessar pasta recebida | Por concessão | Por concessão | Somente reprodução autorizada |
| Publicar no Drive | Concessão por destino | Concessão por destino | Não |
| Gerenciar pasta monitorada | Sim | Exceção explícita | Não |
| Gerenciar a própria segurança e parear dispositivo | Sim | Sim | Sim |
| Configurar servidor, usuários, criptografia, IA, indexadores e montagens | Sim | Não | Não |
| Consultar dados privados alheios e reproduzir para diagnóstico | Suporte auditado | Não | Não |

Visitantes, contas pendentes e desativadas ficam sem acesso protegido. Manter somente os fluxos públicos indispensáveis. O dispositivo pareado obedece ao perfil escolhido, sem poderes de administração, gestão da segurança da conta, pareamento de outros aparelhos, publicação no Drive ou suporte. Diferenciar pesquisa local da pesquisa externa. Permitir gravar o próprio progresso de reprodução ao convidado sem conceder histórico completo.

## Regras de autorização e compartilhamento

- Avaliar no servidor a conta atual, o tipo de sessão, o perfil, as exceções, a operação, o dono e o recurso. Negar por padrão decisões ausentes ou inválidas. Nenhuma exceção individual supera o limite do convidado, do dispositivo ou de uma operação exclusiva de admin.
- A regra de pasta mais específica vence por ação. Bloqueio vence um empate. As ações são listar, reproduzir, exportar para dispositivo, enviar, criar, editar, renomear, mover, excluir, compartilhar e publicar no Drive. Checar origem e destino, inclusive em lotes, alterações recursivas e trabalhos em segundo plano.
- Separar área comum, área individual e audiência restrita. Lista restrita vazia não libera ninguém. Diferenciar no contrato o modo restrito explícito de montagens antigas abertas. Usar IDs estáveis, caminho relativo canônico, identidade da raiz e validação do escopo do dono. Revalidar a concessão se a montagem mudar. Reutilizar os resolvedores seguros do projeto.
- Compartilhamento exige destinatário autenticado e nunca excede os direitos do dono. Revogar ao retirar a concessão ou desativar o dono. Mostrar apenas a subárvore permitida, sem nomes, contagens, miniaturas ou metadados vizinhos. Ocultar conteúdo por preferência visual é independente da autorização.
- Validar os mesmos limites em listas, histórico, recomendações, capas, previews, legendas, mídia direta, segmentos HLS, downloads, links, SSE, nós edge e tarefas assíncronas. Invalidar caches e sessões antigas por versão de política. Testar revogação durante playback. Impedir exportação explícita não equivale a garantir proteção contra cópia de mídia já entregue.
- Manter a autorização por destino do Drive. Exibir na escolha e confirmação se o destino usa criptografia, com estado desconhecido para servidores antigos. Não expor caminhos físicos, material criptográfico ou credenciais.

## Central de acesso e suporte

Em **Configurações → Usuários e permissões**, oferecer filtros por nome, perfil e status, abas de usuários, pastas, dispositivos e auditoria. Permitir criar, editar, convidar com perfil, aprovar, suspender e excluir. Proteger o último administrador ativo inclusive contra ações simultâneas. Revogar sessões e dispositivos e copiar somente permissões. Mostrar as regras herdadas e as exceções e simular o acesso efetivo nos dois sentidos, por conta e por pasta, sem abrir dados pessoais.

Para suporte, exigir nova autenticação interativa com MFA quando aplicável e motivo. Mostrar titular, indicador persistente, prazo restante e botão Encerrar. Permitir consultar histórico, biblioteca, favoritos, arquivos e problemas de download e reproduzir mídia autorizada para diagnóstico. Não gravar progresso, novos itens ou histórico do titular. Bloquear exportação, compartilhamento, alterações de conta ou arquivo, publicação e criação de filas. Registrar início, encerramento, expiração e cada recurso consultado ou reproduzido. Registrar também concessões, revogações, bloqueios e ações destrutivas. Guardar data, ator real, titular, operação, referência segura, resultado e motivo, sem segredos, URLs privadas completas ou dados desnecessários.

## Contratos propostos para implementação

Manter compatibilidade e atualizar tipos Go, TypeScript, OpenAPI e Android. Os caminhos abaixo são relativos a `/api`. Publicação e permissões dependem de autenticação habilitada.

| Método e caminho | Responsabilidade |
|---|---|
| GET `/auth/me/permissions` e `/auth/users/:id/permissions` | Permissões efetivas da própria sessão e consulta administrativa |
| PUT `/auth/users/:id/permissions` | Salvar exceções com versão, rejeitando edição obsoleta |
| PATCH `/auth/users/:id/role` e POST `/auth/users/invite` | Alterar perfil e estender convites com perfil permitido |
| GET `/admin/permissions/preview` e POST `/admin/permissions/activate` | Comparação por pessoa e ativação explícita vinculada à prévia |
| GET e PUT `/admin/permissions/resources` | Consultar e aplicar regras de pasta |
| GET e POST `/shares`, DELETE `/shares/:id` | Listar, criar e revogar compartilhamentos |
| GET `/shares/:id/{files,media}` | Consultar ou reproduzir dentro da raiz concedida |
| POST `/admin/support`, DELETE `/admin/support/:id` | Iniciar ou encerrar suporte |
| GET `/admin/support/:id/{history,favorites,library,mounts,files,media}` | Leitura e reprodução com expiração e auditoria |
| GET `/admin/audit` | Inspecionar eventos somente com autorização administrativa |
| GET `/downloads/recent` | Até 12 torrents concluídos distintos e visíveis, em ordem de conclusão, sem arquivados |
| GET `/publication/destinations` | Acrescentar `encrypted` à representação permitida ao usuário |

A proposta de integração usa `{role, version, active, permissions, overrides}`. O campo `active` indica se a política nova foi ativada. Em `overrides`, ausência herda, verdadeiro libera e falso bloqueia. Chaves previstas em código são `play, search, stream, downloads, files, export, lists, history, share, drive, watch, admin`. A prévia retorna `{digest, active, users:[{id, username, role, changes}]}`. Na ativação, rejeitar digest desatualizado e recalcular.

Persistir em migrações aditivas PostgreSQL. Confirmar o próximo número disponível, 0037 na base revisada. Modelar exceções por usuário, versão da política, regras de recursos, compartilhamentos, sessões de suporte e eventos de auditoria. Os rascunhos de pasta usam `resource_permissions` com `id, owner_id, user_id, mount, mount_key, path, actions, deny`. Reservar dono 0 para escopo comum. Não misturar concessões pessoais e regras administrativas sem distinguir origem e quem pode revogar. Garantir consistência transacional entre decisão, mudança e registro.

## Visual, UX, desempenho e compatibilidade

- **Home** — destacar Retomar com capa, progresso e tempo restante. Busca compacta, recentes, favoritos, recomendações e tendências carregam independentemente. Manter conteúdo disponível quando outra seção falhar, diferenciar erro de lista vazia e oferecer nova tentativa. Preservar cache SWR, SSE, divisão por página, resolução de arte em lote e HLS sob demanda. Uma consulta inicial de notificações.
- **Navegação** — menu lateral recolhível no desktop. No celular, Início, Buscar, Biblioteca, Downloads e Mais conforme o perfil. Miniplayer acima da navegação. Corrigir foco no menu fechado, Escape, retorno de foco, nomes de botões, idioma do documento, tela para rota desconhecida e sobreposição de Incógnito em 320 px.
- **Busca e Downloads** — filtros avançados recolhíveis, filtros ativos removíveis, distinção entre preferir e exigir áudio dual, grade e lista. Resumo compacto expansível, progresso e previsão visíveis, Tocar e Pausar prioritários, ações destrutivas separadas. Preservar pasta monitorada, packs grandes, fila e Drive.
- **Player e clientes** — estados de preparação e recuperação, preservar posição, áudio e legenda durante reconexão. Medir tempo até primeiro quadro, buffering e falhas. Garantir fluxo Android/TV com acervo autorizado sem iniciar torrent novo. Revalidar troca de perfis, D-pad e retorno. Comprovar Safari/iOS e TVs reais separadamente de emulação.
- **Acesso e rotas** — se a configuração de autenticação estiver indisponível, mostrar erro recuperável. Só aceitar modo sem autenticação quando explicitamente informado pelo servidor. Restaurar apenas rotas seguras da PWA instalada após autenticação. Nunca persistir tokens, convites, códigos de pareamento ou URLs de autenticação. Limpar dados legados sensíveis.

Referência de laboratório na base indicada, com Chromium e dados simulados. Ao atrasar tendências em 2,5 s, o primeiro título apareceu em cerca de 3 s. Em 360 × 800, o título do primeiro download apareceu a 547 px. Em 390 px, Tab percorreu 12 controles do menu fechado. O contraste do botão Buscar foi 2,27:1. Repetir nas mesmas condições e guardar evidências antes/depois.

## Fases e critérios verificáveis

| Fase | Responsável técnico | Entrega e aceite |
|---|---|---|
| 1 | Backend e QA | Inventário de rotas, contas, tipos de sessão e concessões. Dados reais ficam fora do Git. Criar fixtures de admin, dois usuários, convidado, pendente, desativado e dispositivo. |
| 2 | Auth e web | Corrigir perfil de convidado, audiência vazia, configuração indisponível e persistência de rotas. Teste falhando antes de cada correção e verde depois. |
| 3 | Backend e banco | Migração, serviço central e política por operação. Cobrir respostas de acesso permitido e negado para todas as famílias de rotas, inclusive mídia e edge. |
| 4 | Backend e web | Perfis, convites, exceções e versão. Testar concorrência, último admin, revogação e isolamento entre abas. |
| 5 | Armazenamento | Herança, compartilhamento e Drive. Comprovar limites entre duas contas, subpastas, mudança de raiz, lotes e revogação em reprodução. |
| 6 | Web | Central administrativa PT/EN, consulta nos dois sentidos e simulação de acesso com evidência visual. |
| 7 | Segurança | Suporte com reautenticação, prazo de 15 minutos, auditoria e reprodução sem efeitos na conta alvo. Validar expiração, encerramento e recusa de escrita. |
| 8 | Clientes | Web, PWA, Electron, Android e TV com o mesmo contrato. Testar Chromium, Firefox, WebKit, teclado, toque e controle remoto. |
| 9 | Operações | Ensaiar a prévia e reversão em banco isolado. Nenhum aumento não aprovado. Não reverter para servidor que ignore restrições já ativadas. Ativação real separada. |
| 10 | Web e desempenho | Com três itens em 360 × 800, primeiro título antes de 300 px. Retomar utilizável antes de tendências. Contraste de texto normal ≥ 4,5:1, alvos principais ≥ 44 px, nenhum foco invisível ou violação grave/crítica nas telas avaliadas. |

Por entrega, registrar PR, revisão independente, evidências de regressão e limitações. Usar testes dirigidos e depois `scripts/ci-arm.sh all` com índice Git revisado, ambiente descartável e contexto ARM configurado. Conferir testes Go, race, TypeScript, Vitest, lint, i18n, build, Electron, smoke HTTP, Playwright, Android, qualidade e dependências conforme AGENTS.md. O script usa o índice, portanto arquivos novos fora dele não entram. Nunca usar o banco da aplicação nos testes.

## Ponto de retomada | 14/12/2026 (quinta sessão)

As fases 1 a 5 entraram na `main` pelo PR #412 (squash `5cc4c7aa`), com CI e CodeQL verdes; nada foi implantado e a política segue desativada. Esta sessão fechou as pendências que sobraram, na branch `feature/access-followups`.

Decisões do proprietário (14/12/2026):

- **Seed do Drive**: para quando a conta perde a permissão `drive` ou a concessão do destino; nada é apagado e ele volta quando o acesso volta. Uma política que não responde não para nada. Vale também com a política inativa para a concessão: no primeiro ciclo depois do deploy, um seed sem concessão para.
- **Dono que compartilha**: continua sem promover downloads e sem usar o RPC Transmission.
- **Conta sem `stream`**: pode reativar o que já está na própria biblioteca ou nos próprios downloads (favoritos não contam). O servidor usa o registro dele, nunca o magnet enviado.
- **Sonarr/Radarr**: a promoção automática para a pasta comum é aceita quando a conta poderia usar o RPC (`downloads`, `stream`, `files`), não compartilha pastas e as regras das montagens permitem criar e editar qualquer arquivo no destino (que também não pode ser o `download_dir` nem uma pasta acima dele). Uma conta com regras de pasta continua sem o RPC, como antes.

Também corrigido: tela de "permissões indisponíveis" com "tentar novamente"; renomeio por IA que nunca rodava (ordem de inicialização desde `68a30d4b`), que **passa a rodar** em downloads de um único arquivo de vídeo quando há IA configurada (outros tipos ficam onde estão), menos nos do Sonarr/Radarr e nos com destino escolhido; torrent inteiro dado por concluído com a pasta incompleta; promoção cancelada na fila que rodava mesmo assim; arquivo surgido durante uma cópia que era substituído; entrada de retomada descartada com a unidade desmontada; funções acima do limite de complexidade.

### Evidências da quinta sessão (14/12/2026, PostgreSQL 16 descartável, sem dados reais)

- `gofmt`, `go vet` e `golangci-lint --new-from-rev=origin/main` limpos; `go test ./cmd/... ./internal/...` com 73 pacotes verdes. A última correção (nomes conflitantes em `internal/renamer`) veio depois: `renamer` e `downloads` foram rodados de novo por inteiro.
- `-race` em `access`, `publicationseed`, `handlers/local`, `renamer` e nos testes de promoção, stream e política de `handlers` e `cmd/server`: limpo.
- Web: `tsc`, `check:i18n`, `npm run build` e `vitest` (230 arquivos, 1773 testes) verdes; `eslint` sem erros, 71 avisos (no limite).
- Smoke do binário final em rede isolada: sobe com banco vazio, autentica e responde às rotas tocadas, sem erro no log. A tela de permissões indisponíveis foi conferida em Chromium, em desktop e 360 px.
- OWASP dependency-check: só `minimatch` (baixa). `govulncheck`: 6 falhas na biblioteca padrão do Go 1.27.4, todas corrigidas no 1.27.5 e anteriores a esta entrega.
- Revisão bloqueante independente, 2 rodadas: a primeira com 1 🔴 (cópia de pasta sobrescrevia arquivo alheio) e 6 🟡, todos corrigidos com teste antes; a segunda sem 🔴 nem 🟡.
- Não executados: CI ARM, Playwright (`scripts/e2e-smoke.sh`) e Sonar (rodam ou são cobrados no PR).

### Entregue na fase 5

- **Migração 0038** (aditiva): `resource_versions`, `resource_permissions` e `shares`, com índices por usuário e montagem. O rascunho sob a build tag `accessfolders` e o arquivo `Folders.test.pending.txt` deixaram de existir: o código de pastas entra no build padrão e os testes de tela estão em `web/src/components/access/Access.test.tsx`.
- **Rotas**: `GET`/`PUT /api/admin/permissions/resources`; `GET`/`POST /api/shares`, `DELETE /api/shares/:id`, `GET /api/shares/:id/{files,media}` (`internal/access/folder_http.go`).
- **Regras de pasta nos arquivos locais**: as rotas de `/api/local/*` passam pela regra do recurso, no guarda central (`internal/access/resource_guard.go`) e, onde a rota toca mais de um caminho, no próprio handler (`requireResources` em legendas, texto, envio, mover, renomear, excluir e ocultos); a exportação explícita (`GET /api/local/file?download=1`) exige `export`.
- **Revogação durante a reprodução**: toda resposta de mídia local passa por `WatchPlayback`, que reconfere a cada 2 s, antes da próxima escrita, as permissões da conta, a regra da pasta e o arquivo de origem.
- **Revisão do Codex antes da interrupção**: convidado assiste a pasta recebida sem precisar de `share`; com a política ativa o convidado grava a própria posição de reprodução mesmo passando pelo filtro legado; o RPC Transmission passou a consultar a política (`Handler.SetAccessCheck` ← `access.Service.RPCAllowed`); testes de isolamento de biblioteca e listas entre contas.
- **Web**: `components/access/{Folders,CommonFolders,FolderLoad}.tsx` em Configurações → Conta. Conferido pelo Codex no Chromium, em 360 × 800 e com dados simulados, para os três perfis.

### Concluído na quarta sessão: as quatro falhas da segunda revisão externa

A revisão externa confirmou corrigidos torrents, SSE, miniaturas/legendas e compartilhamento da raiz, deu Drive, destinos e transferências como parciais e apontou quatro falhas. Cada uma foi reproduzida por um teste que falhava antes da correção.

1. **Promoção na fila executava depois da revogação.** A permissão passou a ser perguntada de novo quando a cópia vai começar (`handlers.runPromotePlan`), tanto para a promoção pedida por rota quanto para a retomada no início. Recusada ou sem resposta, o job falha, nada é movido e a entrada fica pendente. Os movimentos do worker de downloads e a movimentação local já perguntavam dentro do job.
2. **Publicação no Drive seguia sem o registro da origem.** Sem nenhuma linha de download com o caminho da cópia, a política ativa recusa (sem caminho não há pasta a julgar). A recusa não é terminal.
3. **Compartilhar uma pasta bloqueava o dono (403).** Regras que limitam a conta (`access.Restricted`) foram separadas das pastas que ela compartilha (`access.HasRules`). A navegação de destinos saiu da lista de rotas sem regra aplicável (o handler já pergunta à checagem de destino, que só admite raízes privadas); `link`, `dedup-check` e `publication/direct` olham só as regras sobre a conta. A promoção continua olhando as duas coisas, porque move arquivos.
4. **Falha de leitura apagava a transferência pendente.** Só "não existe" conta como origem ausente; destino ilegível ou falha ao regravar o caminho na linha do download mantêm a entrada.

A revisão independente dessas quatro correções achou mais dois problemas, também corrigidos com teste antes:

5. **Uma cópia na fila podia sobrescrever um arquivo alheio.** A regra de não sobrescrever valia só no pedido, e qualquer entrada pendente fazia o destino existente parecer "cópia minha interrompida". Um teste reproduziu o destino substituído e a origem apagada. A regra passou a valer também quando a cópia começa, e a entrada só é dona do destino depois que a cópia de fato começou (`internal/handlers/promote_claim.go`). Entradas gravadas antes continuam lidas como iniciadas.
6. **Duas cópias para o mesmo nome podiam se destruir** (o pool roda em paralelo). O destino fica reservado no processo até a movimentação terminar.
7. **"Cópia iniciada" não provava que o destino era dela.** Uma retomada sobre destino ocupado só segue se nada ali for diferente da origem, comparando byte a byte (por arquivo, em diretórios). Isso lê as duas cópias, mas só na retomada com destino ocupado.
8. **Seed a partir do Drive começava sem nova pergunta.** O reconciliador agora pergunta a permissão `drive` do dono antes de ligar um pedido pendente.

### Concluído na quarta sessão (14/12/2026): as sete pendências da revisão de entrega

1. **Torrents ativos e acervo.** Com a política ativa, a conta que não pode adicionar torrents (sem `stream`: o convidado, ou o usuário com `stream` bloqueado) só alcança o torrent cujo hash está na própria `library` ou nos próprios `downloads`. Vale para todas as rotas de `/api/stream/*` com `:hash` (arquivo, HLS, transcode, miniatura, legendas, viewer, prefetch), `/api/subtitles/auto/*`, `/api/preview/*?hash=` (mesmo quando o pedido também traz `mount`) e a exportação de playlist. A reprodução já aberta é cortada na reverificação de 2 s quando o título sai do acervo. `PUT /api/library/progress` deixou de criar linha de biblioteca para hash fora do acervo (403); os lotes de metadados e de arte respondem só os hashes do acervo, sem `Cache-Control: public`. Favoritos não contam como acervo (são marcadores que a própria conta cria), nem a linha que semeia uma publicação do Drive (`keep_seeding`: quem a escreve é o reconciliador, e a publicação só passou pela pergunta do Drive); ids `local-…` seguem as regras de arquivo local e a saúde do enxame (chave `search`) fica de fora. O auto-download da watchlist só enfileira quando o dono tem `lists` e `downloads` (`access.AutoDownloadAllowed`, `cmd/server/watchlist_access.go`): sem isso a linha criada pelo worker viraria permissão de reprodução. Código: `internal/access/torrent.go`, `resource_guard.go`, `internal/handlers/torrent_collection.go`.
2. **Google Drive.** A fila de publicação volta a perguntar à política antes de cada passo: a permissão `drive` da conta (`publicationdrive.SQLAuthorizer.Policy` ← `access.DriveAllowed`, com a mesma validade do cache de concessões; recusa nunca é guardada) e, para a publicação de um download concluído (`torrent/<hash>/<idx>`), a regra de pasta `drive` de cada pasta que guarda a cópia do dono (`publicationintent.Executor.SourceGuard` ← `access.DriveSourceAllowed`). A mesma pergunta é feita no pedido (`PublishDownload`). Recusa não é terminal: o worker recua e pergunta de novo. Arquivo fora das montagens não tem regra que o nomeie e é aceito; arquivo em montagem que a conta não vê, ou na pasta pessoal de outra conta, é recusado. A publicação direta do enxame não lê arquivo do nó. Montagem que não responde em 5 s (`internal/boundedfs`) devolve "não sei" em vez de prender a fila, que roda um item por vez.
3. **Destinos de download.** `GET /api/downloads/destinations`, `POST /api/downloads`, o lote e a navegação (`/api/downloads/dest/browse`, que agora pergunta pela pasta listada) fazem à política a pergunta do worker (`access.DestinationAllowed`, o mesmo julgamento de `DownloadAllowed` com o erro separado). O que o worker recusaria não é oferecido nem enfileirado: 403 na recusa, 503 quando a política não pôde ser consultada, 400 para destino inexistente. O destino padrão é julgado como o worker o resolve (`download_dir/<usuário>`). A lista lê as montagens em vigor (`localBrowser.Config`), não as carregadas na inicialização. A pasta monitorada deixa o arquivo esperando quando a checagem não pôde ser feita (`watchfolder.ErrDestinationUnknown`), em vez de movê-lo para `_failed/`.
4. **Transferências interrompidas.** `handlers.ReconcilePendingTransfers` pergunta de novo antes de retomar uma promoção (`access.TransferAllowed`: permissão `downloads` e nenhuma regra de pasta sobre a conta, o que as rotas `POST /api/downloads/:id/promote` e `/api/downloads/promote` exigem). Na recusa, ou sem resposta da política, a entrada fica pendente: nada é copiado nem apagado e a pergunta se repete no próximo início. A movimentação que já tinha terminado antes do reinício (origem ausente) só é registrada, sem pergunta.
5. **SSE.** `access.WatchPlayback` cancela o contexto do pedido quando a permissão cai: os laços de `/api/events` e `/api/search/stream` terminam, a conexão fecha e o cliente web reconecta (`web/src/lib/eventStream.ts` já reagenda). O corte acontece na primeira escrita depois da revogação: um evento ou o heartbeat (25 s em eventos, 15 s na busca).
6. **Miniaturas e legendas.** Com a política ativa, o nome em cache da miniatura e da legenda extraída leva a identidade do arquivo de origem, a mesma usada no HLS: arquivo trocado não herda miniatura nem legenda. Com a política inativa os nomes são os de antes (`internal/handlers/local/local_derived.go`).
7. **Compartilhamento.** `POST /api/shares` recusa caminho vazio (400): o compartilhamento sempre nomeia uma subpasta, nunca a raiz pessoal inteira. A tabela `shares` ganhou `CHECK (path <> '')` na migração 0038, que ainda não foi publicada.

Contrato que mudou num teste antigo: em `TestEnforceAfterActivation` o convidado "assiste" só o que está na própria biblioteca.

### Evidências da quarta sessão (14/12/2026, PostgreSQL 16 descartável em contêiner local, sem dados reais)

- `go build ./...`, `gofmt -l cmd internal` e `go vet ./cmd/... ./internal/...` limpos. `golangci-lint` 2.15.0 com `--new-from-rev=HEAD`: 0 apontamentos. Nenhuma função tocada acima de 15 de complexidade cognitiva.
- Testes de regressão novos ou ampliados: `internal/access/torrent_db_test.go`, `background_db_test.go`, `share_db_test.go`, `playback_test.go`, `download_test.go`; `internal/handlers/torrent_collection_test.go`, `transfer_reconcile_test.go`, `download_destinations_test.go`; `internal/handlers/local/local_source_test.go`; `internal/publicationdrive/grants_test.go`, `internal/publicationintent/authz_class_test.go`, `internal/publicationrequest`; `internal/downloads/completed_sources_test.go`; `internal/watchfolder/review4_fixes_test.go`; `cmd/server/publication_access_test.go`, `watchlist_access_test.go`. Vistos falhando antes da correção ou conferidos por mutação (voltam a falhar quando a correção é retirada): acervo nas rotas de torrent, progresso que criava linha de biblioteca, lotes, raiz pessoal compartilhada, SSE que não fechava, nome de miniatura e legenda, permissão da retomada de promoção, watchlist sem política e linha de semeadura do Drive (as duas consultas).
- **Ponta a ponta com a política ativa** (`cmd/server/access_active_e2e_test.go`, `TestActivePolicyEndToEnd`): o roteador real (autenticação, política, guardas legados e handlers) atrás de um socket, com contas e tokens reais e a política ligada pela própria rota de administração (`preview` → `activate`). Cobre o acervo de torrents do convidado, o progresso, o compartilhamento da raiz, os destinos oferecidos e aceitos, a watchlist e o fechamento do SSE ao desativar a conta. O cliente de torrents é o de teste, sem rede. Drive e retomada de transferências não passam por esse roteador e ficam nos testes de integração dos próprios pacotes.
- Pacotes Go tocados, rodados por inteiro e verdes (14 pacotes, saída 0): `cmd/server`, `internal/access`, `internal/handlers`, `internal/handlers/httpshared`, `internal/handlers/local`, `internal/downloads`, `internal/publicationdrive`, `internal/publicationintent`, `internal/publicationrequest`, `internal/publicationworker`, `internal/watchfolder`, `internal/watchlist`, `internal/db` e `internal/transfer`. `internal/access` e `cmd/server` foram repetidos sobre o código final (os ajustes posteriores à 2ª rodada da revisão só tocaram esses dois).
- CI ARM nº 4 (host ARM da CI, árvore `97cb07c4…`, anterior às quatro correções): o contêiner terminou com código 0, com 229 arquivos do Vitest verdes e 0 erros de lint (lido no log remoto, porque o processo local tinha sido interrompido).
- CI ARM nº 5 (árvore `127dc0cd…`): falhou pelo limite de 20 min por pacote em `internal/handlers` e `internal/publicationintent`; os testes em execução no estouro tinham 1 s e 3 s. Causa provável: a nº 4 continuou rodando no mesmo host (2 CPUs) depois de interrompida só localmente, somada a um job do Gitea Actions.
- CI ARM nº 6, sobre as quatro correções: interrompida aos 30 min, por validar código já superado.
- CI ARM nº 7: interrompida antes de começar os testes, para incorporar os dois commits novos.
- CI ARM nº 8, sobre o código final na base `3253be25`: os testes Go rodaram (inclusive `internal/handlers`, 879 s, e `publicationintent`, 828 s) e um só falhou, `TestContractCheckerAllocatesNothingPerWindow` em `internal/publicationpieces`, pacote que a branch não toca. Ele mede alocação do processo inteiro; passou 200 vezes localmente e nas CIs nº 3 a 5, então é provável instabilidade. As etapas seguintes (race, frontend, lint, smoke) não rodaram.
- **CI ARM nº 9** (host ARM da CI, base `3253be25`, árvore `2afbdede…`): `scripts/ci-arm.sh all` com **saída 0**. Go com cobertura de 87,5% (piso 86,2%), etapa de race, Vitest com 229 arquivos verdes, i18n, eslint, build, golangci-lint com 0 apontamentos e smoke de `/healthz`. Depois dela só este documento mudou.
- `-race` local no que a etapa de race da CI não cobre: testes de promoção e retomada de `internal/handlers`, `internal/access`, `internal/publicationseed`, `internal/transfer` e os testes de política de `cmd/server`, todos verdes.
- `internal/handlers` leva de 11,5 a 15,5 min no host ARM, então a folga para o limite de 20 min é pequena quando o host está ocupado. Parar o processo local não para a CI no host: é preciso `docker compose down` no projeto dela.
- **Revisão bloqueante independente** (um subagente, somente leitura, o mesmo nas três rodadas; nas rodadas 2 e 3 ele recebeu a lista do que foi alterado para conferir). 1ª rodada: nenhum 🔴 e 2 🟡 (o auto-download da watchlist virava permissão de reprodução; a retomada de promoção perguntava `files` em vez de `downloads`), mais 10 🟢. 2ª rodada: nenhum 🔴 nem 🟡, os dois achados dados como fechados, 8 🟢. 3ª rodada, o limite: nenhum 🔴 e 1 🟡 num teste novo (inserção em `downloads` sem duas colunas obrigatórias), com o código de produção conferido. O teste foi corrigido e passa, e a mutação das duas consultas foi feita depois; **essa correção não passou por nova rodada**. Os 🟢 não corrigidos estão em Limitações. Não houve revisão humana.
- As quatro falhas da segunda revisão externa: testes que falhavam antes e passam depois (`transfer_reconcile_test.go`, `publication_access_test.go`, `share_db_test.go`, `background_db_test.go`, `access_active_e2e_test.go`); `internal/access` e `cmd/server` verdes por inteiro no código final; 0 apontamentos do `golangci-lint`.
- `internal/handlers` inteiro no código final: verde (732 s, PostgreSQL local; compilado antes de incorporar os dois commits de dependências, que a CI nº 8 cobre).
- Revisão independente das quatro correções, três rodadas (o limite): primeira sem 🔴 e com dois 🟡 (itens 5 e 8); segunda sem 🔴, com dois 🟡 (itens 6 e 7); terceira sem 🔴 nem 🟡. Os itens 5 a 8 têm testes que falhavam antes (`transfer_clobber_test.go`, `transfer_resume_test.go`, `publicationseed/allowed_test.go`). Ficaram três notas menores, sem correção: a reserva vale só para o mesmo destino exato entre promoções; uma cópia falha com o destino invisível ainda pode fazer um diretório pela metade perder a retomada; nenhum teste falharia se a reserva fosse solta antes da cópia.
- **Não executado**: Playwright (`scripts/e2e-smoke.sh`: fora da CI ARM, sobe um cliente BitTorrent com DHT na rede do host e exige `E2E_ALLOW_HOST_NETWORK=1`, decisão que ficou com o Luiz; as especificações dele supõem a política inativa), Sonar, dependency-check, Android e verificação manual no navegador. Não houve mudança no web nesta sessão.

### Concluído na terceira sessão (13/12/2026)

A revisão de entrega do Codex tinha apontado duas falhas e parou com o worktree sem compilar (chamadas inseridas, auxiliares ainda não escritos). As duas estão fechadas:

1. **Destino de downloads enfileirados.** O worker volta a perguntar à política antes de cada escrita, pelo contrato `downloads.DestinationCheck` → `access.Service.DownloadAllowed`: ao abrir o torrent, depois dos metadados (já com o nome da pasta), ao adotar arquivos num torrent em andamento (grupo inteiro), antes da movimentação final, na finalização no próprio destino (cada pasta candidata julgada como o diretório exato), no atalho de deduplicação por link e no renomeio por IA. Com a política ativa só é aceita uma raiz privada do usuário: uma montagem `UserSubpath` visível a ele, ou `download_dir/<usuário>` enquanto nenhuma montagem configurada a expõe (igual, acima ou abaixo, pelo nome ou por link). A promoção automática para *arr é recusada. A recusa falha fechado e é tentada de novo como qualquer erro de movimentação (3 tentativas). Com a política inativa a resposta vem do estado em cache e é sempre "permitido".
2. **Cache e HLS depois de trocar a origem.** Com a política ativa, a chave do cache local, a da sessão HLS e a da legenda extraída levam a identidade do arquivo (tamanho e data de modificação; dispositivo e inode fora de montagens remotas). Arquivo trocado não reaproveita cópia nem sessão antigas; arquivo removido responde 404 em arquivo, playlist, segmento e cache. A reprodução já aberta é cortada quando o arquivo é trocado ou removido; uma montagem que para de responder é tolerada por até 5 reverificações seguidas (cerca de 10 s), nunca uma permissão ou regra retirada. Com a política inativa as chaves são byte a byte as de antes.

Ajustes que saíram das rodadas de revisão: a pasta de um torrent nunca termina no meio de um caractere (o corte em 200 bytes respeita o limite do caractere; os demais nomes continuam idênticos); `LocalHLSSegment` e `LocalSidecarRead` voltaram ao limite de complexidade.

### Evidências da terceira sessão (13/12/2026, PostgreSQL 16 descartável em contêiner local, sem dados reais)

- `go build ./...`, `gofmt -l cmd internal` e `go vet ./cmd/... ./internal/...` limpos. `golangci-lint` 2.15.0 (a versão da CI) com `--new-from-rev=HEAD`: 0 apontamentos.
- Teste que já existia e falhava antes da correção: `TestActiveCacheRejectsReplacedAndMissingSource` (reaproveitava a cópia antiga e respondia 200 para origem removida). Testes de regressão novos: `internal/downloads/destination_access_test.go`, `sanitize_test.go`, `move_cancel_test.go`; `internal/access/download_test.go`, `resource_guard_test.go`; `internal/handlers/local/local_source_test.go`. Dois deles foram conferidos por mutação (voltam a falhar quando a correção é retirada): torrent movido pela metade e raiz padrão ligada por link.
- Suítes Go completas, todas verdes: `internal/downloads` e `internal/access` sobre o código final indexado; `internal/handlers`, `internal/handlers/local`, `internal/handlers/httpshared`, `internal/localcache`, `internal/local`, `cmd/server` e `cmd/migrate-auth` sobre o código da 3ª rodada (os ajustes posteriores só tocaram `internal/access` e `internal/downloads`).
- CI ARM nº 2 (Codex, antes das duas correções): `scripts/ci-arm.sh all` com saída 0 no host ARM da CI, 119 arquivos, árvore `056922991180349b02a366ef6ce320d717009418`. A nº 1 tinha falhado por falta de disco no Docker do outro host.
- **CI ARM nº 3** (árvore final `2bcd8176…`, 137 arquivos): `scripts/ci-arm.sh all` com **saída 0** no host ARM da CI. Go: 73 pacotes verdes, 14 deles repetidos na etapa de race (entre eles `internal/downloads`, `internal/handlers` e `internal/localcache`; `internal/access` e `internal/handlers/local` não fazem parte dessa etapa). Web: eslint dentro do limite de avisos, Vitest com 229 arquivos e 1769 testes verdes, build. `golangci-lint`: 0 apontamentos. Smoke de `/healthz` e artefato de cobertura recuperados.
- **Revisão bloqueante independente** (um subagente, somente leitura; nas rodadas 2 e 3 ele recebeu a descrição das correções a conferir), 3 rodadas, o limite: a 1ª apontou 5 🟡 e nenhum 🔴 (falha de banco derrubando download concluído, raiz padrão sob montagem, renomeio por IA sem checagem, nome de pasta inválido, corte de reprodução por falha passageira de montagem); a 2ª achou 1 🔴 **criado pela minha própria correção** (torrent movido pela metade dado como concluído) e 1 🟡 (a tolerância não era alcançada); a 3ª terminou sem 🔴 nem 🟡 e com 5 🟢. Três desses 🟢 foram corrigidos depois (montagem com caminho relativo, serviço sem navegador de arquivos, comentário) e **não passaram por nova rodada**; os outros dois estão em Limitações. Não houve revisão humana.
- **Não executado na terceira sessão**: o smoke E2E com Playwright, teste de ponta a ponta com a política ativa (feito na quarta sessão, ver acima), Android, Sonar, dependency-check e verificação manual no navegador.

### Entregue nas fases 1 a 4 (sessões anteriores)

- **Fase 1 (inventário)**: 257 rotas `/api` do router completo e as do edge foram classificadas por operação. `cmd/server/access_routes_test.go` percorre `router.Routes()` (primário e edge) e falha se alguma rota ficar sem classificação; outro teste lê `adminAPI.<MÉTODO>("…")` no código e exige `admin`. Fixtures de admin ×2, dois usuários, convidado, pendente e desativado em `internal/access/service_db_test.go` (`newFixture`). Tipos de sessão cobertos: interativa, dispositivo (`amr=device`) e media token (mesma decisão por banco).
- **Fase 2 (regressões)**: falha da configuração de auth vira tela recuperável e só um booleano explícito desliga a auth (`AuthContext.tsx`, helpers `readAuthEnabled`/`restoreUser`); rota salva da PWA passa por `safeRoute` ao salvar e restaurar (`App.tsx`, `lib/bootRoute.ts`); `lang` do documento acompanha o idioma; menu móvel fechado fica `inert`, um só sino, Escape fecha e devolve o foco (`components/useDrawerA11y.ts`); Home mostra Retomar sem esperar tendências/saúde e não pede trilhos sem permissão; montagem `restricted` com audiência vazia não libera ninguém (`config.ExternalMount.VisibleTo`, validação no PUT e no card, seletor de usuário agora acessível por teclado); perfil convidado na criação, no convite e na lista de usuários.
- **Fase 3 (serviço e política)**: pacote `internal/access` — chaves `play, search, stream, downloads, files, export, lists, history, share, drive, watch, admin`; padrões, tetos por perfil e teto de dispositivo (sem `admin`, `drive`, `share`, `watch`); visão legada antes da ativação; `Classify` com negação por padrão; middleware `Enforce` que nada muda antes da ativação e, ativo, decide com papel/status/exceções do **banco** (nunca do token), reescreve as claims com o perfil em vigor (`auth.SetClaims`), nega rotas desconhecidas e contas não ativas, e falha fechado (503) sem estado conhecido. Cache por nó com TTL de 5 s, valor obsoleto servido no máximo 15 s, invalidação imediata no mesmo nó (contador de geração).
- **Migração 0037** (aditiva, idempotente; down recusa enquanto ativa e apaga a auditoria): `access_policy` (linha única inativa), `user_permissions` (exceções versionadas), `access_audit`, coluna `auth_tokens.role` (convite `user`/`guest`).
- **Fase 4 (parcial)**: `GET /api/auth/me/permissions`, `GET`/`PUT /api/auth/users/:id/permissions` (versão obrigatória, 409 se obsoleta, chave desconhecida 400), `GET /api/admin/permissions/preview`, `POST /api/admin/permissions/activate {digest}` (prévia recalculada na mesma transação), `POST /api/admin/permissions/deactivate` (acréscimo ao contrato, necessário para reverter), `GET /api/admin/audit`. Convite com perfil (`POST /auth/users/invite {email, role}`). Último admin efetivo protegido em exceções, ativação, desativação de status e exclusão, com trava consultiva compartilhada (`auth.PolicyLockSQL`), inclusive contra ações simultâneas. Auditoria na mesma transação com referência sem segredos. OpenAPI: `/api/auth/me/permissions` + `PermissionView` no contrato lean-back.
- **Web**: `auth/permissions.tsx` (um snapshot, falha fechado, recarrega após salvar/ativar e em 403 com `permission`), `auth/routePermission.ts`, rotas bloqueadas mostram "Sem acesso", rota desconhecida mostra "Página não encontrada", menu esconde telas proibidas; `components/access/Policy.tsx` (editor Herdar/Permitir/Bloquear e prévia com confirmação) ligado a Usuários e à aba Conta. Textos PT/EN.

### Evidências das fases 1 a 4 (segunda sessão)

- Go: `go vet ./cmd/... ./internal/...` limpo; pacotes `internal/access`, `internal/auth`, `internal/db`, `cmd/server` verdes com banco; suíte completa `go test -p 4 -timeout 20m ./cmd/... ./internal/...` (mesmas flags do CI) verde, 73 pacotes; `go test -race` em `internal/access` e `internal/auth` verde. Duas execuções anteriores sobrepostas no mesmo banco estouraram o timeout padrão de 10 min (`handlers`, `publicationintent`) por contenção; a execução isolada final passou. O contêiner de teste foi encerrado.
- Web: `tsc` limpo, `vitest` 229 arquivos e 1754 testes verdes, `eslint` 0 erros e 71 avisos (no limite), `check:i18n` OK, `npm run build` OK.
- Revisão bloqueante independente (subagente, somente leitura): rodada 1 encontrou 3 🔴 (claims do token usadas pelos handlers, rotas globais classificadas como `stream`, último admin sem proteção fora das exceções) e 6 🟡; todos corrigidos com testes de regressão, exceto os itens registrados em Limitações. Rodada 2 achou 2 🔴 novos, introduzidos pelas correções (bloquear `play` fechava as rotas próprias de segurança; a atualização do snapshot em 403 desmontava a página e podia entrar em laço) e 1 🟡 (`/api/metrics` e `/debug/pprof` fora do `Enforce`); corrigidos com testes (`TestBlockingPlayKeepsOwnSecurity`, `web/src/auth/permissions.test.ts`). Rodada 3 (limite de 3): **nenhum 🔴**; restam os 🟡 registrados em Limitações (RPC Transmission, convidado e torrents). Revisor: um único subagente independente, somente leitura; não houve revisão humana nem do Codex.
- **Não executado**: `scripts/ci-arm.sh all` (usa o índice Git; os arquivos novos ainda não estão no índice), `-race` nos demais pacotes, golangci-lint (não instalado localmente), Playwright, Android, Sonar, dependency-check.

### Limitações e decisões pendentes

Decisões para o Luiz:

- **Dispositivo pareado**: além do plano (admin, Drive), também bloqueia `share` e `watch` por prudência.
- **Raiz pessoal sob outra montagem**: a regra "uma montagem traz audiência" protege só a raiz padrão `download_dir/<usuário>`. Uma montagem `UserSubpath` real colocada dentro de outra montagem configurada continua aceita como privada.

Limitações conhecidas:

- Um download já em andamento quando o acesso é retirado continua gravando até terminar e é recusado na finalização; a checagem acontece ao iniciar, ao resolver os metadados e ao finalizar.
- Com a política ativa, origem ausente responde 403 nas rotas de reprodução (o guarda roda antes do handler); o 404 aparece em `DELETE /api/local/cache` e nos handlers sem o guarda.
- Nome de torrent com caracteres de controle C1 (U+0080 a U+009F) é recusado com a política ativa; a pasta desses nomes foi mantida para não mover downloads em andamento. Nomes com mais de 200 bytes que antes eram cortados no meio de um caractere mudam de pasta na atualização: um download em andamento com esse nome recomeça na pasta nova (antes o caminho nem era aceito pelo PostgreSQL).
- `download_dir` relativo é recusado com a política ativa.
- Em montagens remotas ou FUSE a identidade do arquivo é só tamanho e data. Uma cópia para o cache local já em andamento não reconfere a origem; cópias antigas saem pelo LRU.
- A checagem de sobreposição consulta o disco de cada montagem; uma montagem remota travada pode atrasar o worker fora do arranjo padrão (montagem `UserSubpath` em `download_dir`).
- Com a política inativa, num nó sem leitura de estado há mais de 15 s, uma falha do banco naquele instante recusa a tentativa; as 3 tentativas cobrem falhas curtas.
- Regra de pasta `drive`: vale para a publicação de download concluído, no pedido e em cada passo da fila. Apagar o download enquanto a publicação espera a deixa recusada (e tentada de novo) até ser cancelada.
- SSE ocioso fecha na primeira escrita depois da revogação: até 25 s em `/api/events` e 15 s em `/api/search/stream`. A visão legada do convidado na prévia é aproximada.
- Ao ativar a política, miniaturas e legendas extraídas antigas ficam órfãs no cache (os nomes mudam). Os caches de sondagem (ffprobe) e de tags de áudio continuam com chave de caminho e data: guardam só metadados.
- Promoção recusada (na retomada ou na fila) fica pendente sem prazo e é perguntada (e registrada no log) a cada início; uma entrada antiga sem dono (`UserID` 0, da época sem autenticação) é recusada sempre com a política ativa. A permissão é conferida quando a cópia começa: a que já está em andamento não é interrompida.
- A lista de destinos lê as montagens em vigor também com a política inativa (era o defeito apontado); os destinos de promoção (`promote_dirs`) ainda são os da inicialização. A pergunta de destino usa contexto próprio com limite de 5 s, não o do pedido.
- Com a política ativa, uma montagem travada adia (sem falhar) toda publicação de download concluído: decidir se o arquivo está numa montagem exige resolver a raiz de cada uma. A checagem cobre o `stat` das raízes e do arquivo (5 s, uma espera por montagem); a resolução de links que vem depois não tem limite de tempo.
- Acervo e semeadura do Drive: a conta sem `stream` que pede à mão o download do mesmo arquivo que já é semeado a partir do Drive recebe de volta a linha de semeadura, que continua fora do acervo (outro arquivo do torrent, ou o torrent inteiro, cria linha própria e entra).
- Auto-download da watchlist: se a política não responder naquele instante, o auto-download daquele resultado se perde (o aviso com o magnet continua), como já acontecia com qualquer erro de enfileiramento. Watchlist antiga sem dono (`UserID` 0) não enfileira com a política ativa.
- **Rollback**: servidor anterior à 0037 ignora `auth_tokens.role` e a política; anterior à 0038 ignora regras de pasta e compartilhamentos. Nunca reverter com a política ativa, convites de convidado pendentes ou regras de pasta em uso.
- Promoção que nunca começou e cuja origem o usuário apagou fica na fila de retomada enquanto a linha do download existir: não há como distingui-la de uma unidade desmontada.
- O mesmo arquivo publicado em dois destinos, com a concessão de um deles revogada: o outro pedido continua semeando o torrent.
- Logo após um reinício ou um desarquivamento, um seed revogado pode ser ativado sem o pin (o reconciliador o para entre o pin e a ativação do worker) e segue enviando até o descarte por ociosidade (30 min por padrão).
- Se um arquivo alheio surge no meio da cópia de uma pasta entre discos, a cópia para com erro e a pasta fica dividida; a retomada descarta a entrada porque o destino difere. Nada é perdido nem sobrescrito, mas o movimento é concluído à mão.

### Próximo passo sugerido

1. Revisar o PR das pendências e fazer o merge.
2. Atualizar o Go para 1.27.5 em PR próprio (o `govulncheck` aponta falhas na biblioteca padrão do 1.27.4).
3. Fases 6 a 10: central administrativa completa (abas, filtros, simulação), suporte auditado, Android/TV com `/auth/me/permissions`, ensaio de prévia e reversão em banco isolado, metas de desempenho e acessibilidade.
