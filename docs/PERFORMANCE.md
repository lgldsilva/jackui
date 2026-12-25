# Performance — the N+1 backlog (frontend loops → backend batch)

> Auditoria de 3 frentes (player/local, busca/biblioteca, geral+backend) dos loops
> em que o **frontend faz uma chamada de backend por item de uma lista**, quando
> **uma chamada batch** resolveria tudo. Sibling de [design-decisions.md](design-decisions.md).

## O princípio (diretriz do projeto)

**Lista no cliente = UMA chamada batch no backend, não um loop N+1.**

Causa-raiz arquitetural: o fetch vive no **componente-folha** (o card/row/badge/grupo de
playlist) em vez de no **dono da lista**. Cada folha é auto-suficiente e dirigida por hook
(`useTmdbMatch`, `useThumbnail`, `useTrack`, `SeedBadge`, `usePlaylistTracks.resolveOne`),
o que é composição React limpa mas **garante uma requisição por folha** — nenhuma camada
enxerga "todos os hashes/paths/títulos da tela de uma vez". Há dedupe parcial em escopo de
módulo (`tmdbSessionCache`, `localProbeCache` no servidor), mas só colapsa duplicatas
exatas, não os N itens distintos. O backend reflete a mesma lacuna histórica: tinha
`/downloads/batch/{pause,resume,delete}` mas nenhum batch para metadata, health, play-probe,
art-resolve ou favorites.

**Padrão de correção (uniforme):** (1) subir o fetch da folha pro dono da lista; (2) adicionar
um endpoint batch no servidor que faz o loop da lógica per-item existente sob concorrência
limitada; (3) semear um cache compartilhado uma vez; (4) as folhas leem do cache (zero fetch).

## Backlog priorizado

Legenda: ✅ = entregue · ⬜ = pendente.

| # | N+1 | Onde (frontend → API) | Chamadas/uso | Batch | Estado |
|---|-----|----------------------|--------------|-------|--------|
| **1** | Lista de faixas local: 1 ffprobe por arquivo | `usePlaylistTracks` skeleton local + `LocalPage playPlaylist` → GET `/api/local/play` | ~47 p/ álbum de 47 | **POST `/api/local/play/batch`** {mount,paths[],forceHLS?}; `skeletonGroup` marca local 'ready' sem fetch, `playPlaylist` pré-aquece a pasta 1× | ✅ **feito** (batch handler + skeleton + pre-warm) |
| **2** | `tmdbMatch` por card (Search/History/Favorites/Watchlist/Library) | `ResultCard useTmdbMatch`/`useThumbnail` → GET `/tmdb/match` | ~30-50 por grade | **POST `/tmdb/match/batch`** {titles[]}; `tmdbMatch` faz coalescing (~40ms) → 1 POST; semeia o cache de `tmdb.ts` | ✅ **feito** (coalescing + `matchTitlesConcurrent`) |
| **3** | `streamHealth` (peek) por `SeedBadge` | `SeedBadge.tsx` peek → GET `/stream/health/:hash` | ~N (até 2N na busca) | **POST `/api/stream/health/batch`** {hashes[]} (peek-only); `streamHealth(peek)` faz coalescing → 1 POST | ✅ **feito** (peek batch; probe segue single) |
| **4** | Metadata de playlist (torrent) warm-cache: 1 `/stream/metadata` por item | `usePlaylistTracks.resolveOne` → GET `/stream/metadata/:hash` (+`/stream/add` frio) | N por playlist de N | **`POST /api/stream/metadata/batch`** {hashes[]}; só `streamAdd` nos misses frios | ✅ **feito** (batch warm + `metadataPeekCache`; `streamAdd` só nos misses) |
| 5 | Download create por arquivo (sem batch-create) | `AddTorrentModal`/`DownloadModal` picks.map → POST `/downloads` | M por pick; N×M | **POST `/api/downloads/batch`** {items[]} | ✅ **feito** (`DownloadsBatchCreate` + `downloadBatchCreate` no `DownloadModal`/`AddTorrentModal`) |
| 6 | `resolveArt` por tile da biblioteca no miss (204) | `LibraryPage` onArtError→resolveArt → POST `/stream/art/:hash/resolve` | até ~50 resolves frios | **`POST /api/stream/art/resolve/batch`** + batch após `libraryList` | ✅ **feito** |
| 7 | `streamDrop` por download no delete em massa | `DownloadsPage.tsx` targets.map→streamDrop → DELETE `/stream/:hash` | N | **`POST /api/stream/drop/batch`** {hashes[]} | ✅ **feito** |
| 8 | Art `<img>`: 1 round-trip por card | `Thumbnail`/`LibraryPage` streamArtURL → GET `/stream/art/:hash` | ~50+/página | resolve (#6) → `artPresence` / `hasArt`; `<img>` só monta se art existe (`shouldMountArtImg`). Bytes ficam por-`<img>` (HTTP/2) | ✅ **feito** |
| 9 | `favoriteSetFolder`/`favoriteRemove` por nome | `FavoritesPage.tsx` names.map → PATCH/DELETE | 1 por favorito | **`POST /api/stream/favorites/batch/{folder,remove}`** | ✅ **feito** |
| 10 | `downloadStopSeed` por item | `DownloadsPage.tsx` ds.map → POST `/downloads/:id/stop-seed` | 1 por item | **`POST /api/downloads/batch/stop-seed`** {ids[]} | ✅ **feito** |
| 11 | Status de cache por arquivo (latente) | `LocalCacheButton` → GET `/api/local/cache/status` | 1 hoje; ~N se badge por-row | **GET `/api/local/cache/status/folder`** | ⬜ |
| 12 | Tags de áudio por faixa (latente) | `MusicPanel useTrack` → `/api/local/audio/meta` | 1 hoje; ~N se sidebar exibir tags | **`/api/local/audio/meta/batch`** | ⬜ |

> #1/#4 são as duas metades do N+1 do `usePlaylistTracks` (local vs torrent) — o **#1 já
> caiu**, falta o #4 pro lado torrent. #6/#8 são o split resolve(JSON, batchável) vs
> bytes(`<img>`, não-batchável) do mesmo grid da biblioteca.

## O que já foi entregue (#1/#2/#3)

Os três N+1 de maior impacto (player local + grades TMDB + swarm health) já foram fechados:

- **#1 — `POST /api/local/play/batch`** (`internal/handlers/local/local_play.go`): resolve
  vários paths de um mount com concorrência limitada (`localPlayBatchConcurrency=2`, teto
  `localPlayBatchMax=500`), reusando o mesmo `synthesizeLocalInfo`/`localProbeCache` do GET
  singular. No front, `skeletonGroup` (`usePlaylistTracks.ts`) monta cada item local já
  `'ready'` a partir do pseudo-hash **sem chamada de backend**, e `LocalPage.playPlaylist`
  dispara `localPlayBatch(mount, paths)` uma vez, só com os **3** arquivos seguintes ao
  clicado (cada um é um ffprobe, lento em montagem remota), pra pré-aquecer as URLs
  (`localPlayableURLCache`). Abrir álbum de 47 faixas = **1** POST em vez de **47** GETs.
- **#2 — `POST /tmdb/match/batch`** (`internal/handlers/tmdb.go`): `matchTitlesConcurrent`
  resolve N títulos (cache 30d server-side) com concorrência 6. No front, `tmdbMatch`
  (`web/src/api/tmdb.ts`) faz **coalescing**: enfileira os títulos numa janela de ~40ms e
  dispara **um** POST, semeando o cache de sessão que cada card lê. Um endpoint mata o N+1
  em 5 páginas (Search/History/Favorites/Watchlist/Library).
- **#3 — `POST /api/stream/health/batch`** (`internal/handlers/stream.go`): peek-only (não
  dispara re-probe), casa a forma do GET singular. `streamHealth(peek)` (`web/src/api/stream.ts`)
  faz coalescing → um POST por página de lista. O caminho de **probe** (re-sondar swarm
  inativo) segue como GET singular de propósito — é sob demanda, não uma varredura de lista.

## Por onde continuar

**#6 (`POST /api/stream/art/resolve/batch`)** entregue — `LibraryPage` dispara 1 batch após `libraryList`; `onArtError` permanece como fallback.

**#7 (`POST /api/stream/drop/batch`)** entregue — `StreamDropBatch` dedupe de hashes + `CloseForHash` por torrent; front (`useDownloadActions`) usa `streamDropBatch` no delete em massa e “remover concluídos” em vez de N `DELETE /stream/:hash`.

**#8 (art `<img>` condicional)** entregue — `web/src/lib/artPresence.ts` + `LibraryPage` só monta `<img src={streamArtURL}>` quando o batch marca presença (`requireKnown`); `Thumbnail` aceita `hasArt?: boolean` (omitido = legacy try/onError). `onArtError`→`resolveArt` segue como fallback mid-session.

**#9 (`POST /api/stream/favorites/batch/{folder,remove}`)** entregue — multi-select move/delete na `FavoritesPage` faz **1** POST em vez de N PATCH/DELETE por nome; cap 500; resposta `{affected,total,failed}`.

**#10 (`POST /api/downloads/batch/stop-seed`)** entregue — um POST com `ids[]`; backend `DropSeed` uma vez por `info_hash` único; `onStopSeedMany` no front.

Próximo alvo: **#11** / **#12** (latentes: cache status e audio meta batch).

## Worked example — `POST /api/local/play/batch` (#1, referência)

> Mantido como o modelo do padrão (o #1 seguiu exatamente esta forma).

**Rota:** `POST /api/local/play/batch`, ao lado do GET `/api/local/play` (mesmo grupo/middleware).
O GET singular continua intacto pro now-playing.

**Request:**
```json
{ "mount": "music", "paths": ["Album/01.flac", "Album/02.flac"], "forceHLS": false }
```
Limitado server-side (`> 500 paths → 413`) pra não disparar ffprobe ilimitado.

**Handler Go** (`internal/handlers/local/local_play.go`, mesmo pacote do `LocalPlay`):
faz probe com **concorrência limitada** (`sem := make(chan struct{}, 4)`) chamando o mesmo
resolvedor (`resolveBatchItem` → `synthesizeLocalInfo`, ffprobe memoizado pelo
`localProbeCache`), e devolve `{items:[{path,kind,url,vcodec,acodec,container,error?}]}`.
Erro por-arquivo é inline (um arquivo ruim não derruba o lote). `forceHLS` só afeta vídeo
(no iOS o front manda `forceHLS: isIOS()` pra pré-aquecer a URL HLS que o vídeo realmente usa).

**Frontend:** `LocalPage.playPlaylist` resolve a pasta UMA vez no clique e pré-aquece;
`skeletonGroup` marca cada grupo local `'ready'` sem fetch; o driver de ativação em
background vira no-op pra playlists locais (as N chamadas ffprobe somem). Grupos de torrent
seguem o caminho `streamMetadata` (será coberto por #4).

## Container memory budget

The compose profile separates the **hard container boundary** from the Go collector's
**soft target**:

| Setting | Default | Scope |
|---|---:|---|
| `JACKUI_MEM_LIMIT` | `2g` | Docker cgroup hard limit for the whole container, including the Go process, mmap/cache and child processes such as ffmpeg. |
| `JACKUI_GOMEMLIMIT` | `1600MiB` | Soft Go GC target (`runtime/debug.SetMemoryLimit`); it can be exceeded and does not cap total RSS. |
| `GOMEMLIMIT` | legacy fallback | Compose reads this only when `JACKUI_GOMEMLIMIT` is unset or empty; migrate to the canonical name. |
| `GOGC` | `75` | GC target ratio. |
| `GOMAXPROCS` | `2` | Go scheduler CPU parallelism, matched to the default `JACKUI_CPU_LIMIT=2.0`. |
| `JACKUI_MAX_CONNS` | `40` | Peer connections per torrent. |
| `JACKUI_PEERS_HIGH` | `200` | Swarm high-water mark. |

These are starting values, not universal sizing rules. Keep the Go target below the
container limit to leave room for memory outside the Go heap. Avoid raising the cgroup
limit or lowering peer caps from a single OOM sample; first correlate container RSS with
active torrents, total peers, transcode sessions and Go heap metrics. The app exports
those workload gauges at `/api/metrics`; use the container/process metrics from the
Prometheus scrape to see RSS versus Go heap.

Production uses a hand-maintained compose file, so changing the versioned compose or
`.env.example` alone does not change the live container. Sync the same resource values to
the server compose and intentionally recreate the service to apply them.

## Incident metrics — `/api/metrics`

`/api/metrics` (admin JWT or `JACKUI_METRICS_TOKEN`; open only with auth disabled) exports,
besides the sampled workload gauges above (`jackui_active_torrents`,
`jackui_torrent_peers_total`, `jackui_network_*`, `jackui_active_transcode_sessions`,
`jackui_cache_bytes_used`, refreshed every 10s), event counters recorded where the
incident happens. Every label value comes from a fixed set (unknown values fold into
`other`); no info_hash, file name, user id, path or error text is ever a label value.

| Metric | Type | Labels | Incident it answers |
|---|---|---|---|
| `jackui_http_requests_total` | counter | `method` (GET…OPTIONS, else `OTHER`), `route` (Gin route template, `unmatched` for 404/SPA fallback), `status_class` | 5xx bursts on one route; 429s from the HLS cap; eternal-502 vs. app errors (no samples = process not serving) |
| `jackui_http_request_duration_seconds` | histogram | `method`, `route` | Slow endpoints (e.g. `GET /api/downloads` regressing to O(files)); long media responses land in `+Inf` by design |
| `jackui_hls_sessions_started_total` | counter | `mode` (`vod`/`event`), `decode` (`hw`/`sw`) | Plays falling back to EVENT/live (no seekbar); GPU-decode cap pushing sessions to software |
| `jackui_hls_session_failures_total` | counter | `reason` (`start_error`, `ffmpeg_exit`, `cuda_oom_fallback`, `relaunch_error`) | ffmpeg dying mid-session, failed session builds, CUDA OOM on the decoder |
| `jackui_hls_admission_events_total` | counter | `event` (`rejected_cap`, `evicted_owner_lru`) | Session cap hit (HTTP 429), one user's playbacks evicting each other |
| `jackui_ffprobe_failures_total` | counter | `probe` (`media`, `duration`), `reason` (`timeout`, `error`, `parse`, `no_duration`) | Probe hangs on a starved torrent (`timeout`), duration probe failing → EVENT fallback |
| `jackui_downloads_init_failures_total` | counter | `outcome` (`retry`, `failed`) | Dead magnets / GotInfo timeouts; retries that end in `failed` |
| `jackui_downloads_stalls_total` | counter | — | Torrents demoted by stall detection (no seed / no progress) |
| `jackui_downloads_stall_pauses_total` | counter | — | Torrents paused after `max_stalls` |
| `jackui_downloads_completions_total` | counter | `kind` (`single`, `group`) | Completion throughput; a flat line with active downloads = stuck moves |
| `jackui_downloads_move_failures_total` | counter | `kind` (`single`, `group`) | Completion moves that gave up after retries (bulk full, permissions, missing file) |
| `jackui_dht_nodes` | gauge | — | DHT cut off (VPN or network down); no sample while unknown or with the DHT off |
| `jackui_peer_port_state` | gauge | `state` (`reachable`, `unreachable`, `unknown`) | `unreachable` = the VPN forwards another port; `reachable` = a public peer connected over TCP in the last hour |
| `jackui_download_disk_free_bytes` | gauge | — | Download disk filling up; no sample while the disk does not answer |
| `go_sql_*{db_name="jackui"}` | gauges/counters | `db_name` | Pool exhaustion: `go_sql_in_use_connections` at `go_sql_max_open_connections` with rising `go_sql_wait_count_total` / `go_sql_wait_duration_seconds_total` |

Caveats when querying:

- **Exclude media routes from latency/SLO queries.** For `/api/stream/*` (progressive
  stream, HLS playlists/segments), `/api/local/file` and `/api/local/hls/*` the recorded
  duration is the length of the transfer, not service latency; one playback can sit in
  `+Inf` for its whole runtime. Filter them out, e.g.
  `route!~"/api/stream/.*|/api/local/(file|hls/.*)"`.
- **Recovered panics are not counted.** A handler panic unwinds through the metrics
  middleware (registered after `gin.Recovery`) before Recovery turns it into a 500, so it
  never reaches `jackui_http_requests_total`. Watch the logs for those.
- `jackui_downloads_init_failures_total` counts once per torrent per attempt (a
  multi-file torrent is one queue unit); inits cancelled by shutdown or removal are not
  counted.

The shutdown watchdog (`cleanupHardDeadline`) is not a metric: it fires during exit, after
the last scrape. It shows up as a container restart plus the "cleanup exceeded" log line.

Example queries: `sum by (route) (rate(jackui_http_requests_total{status_class="5xx"}[5m]))`,
`histogram_quantile(0.95, sum by (le, route) (rate(jackui_http_request_duration_seconds_bucket[5m])))`,
`increase(jackui_hls_session_failures_total[1h])`, `rate(go_sql_wait_duration_seconds_total[5m])`.

## Profiling sob demanda — `/debug/pprof`

O backlog acima nasceu de leitura de código; para medir em vez de adivinhar, o servidor
expõe o `net/http/pprof` — **desligado por padrão**, porque um profile carrega heap e
goroutines (nomes de torrent, caminhos de arquivo, tokens em voo).

Ligar (`cmd/server/pprof.go`):

| Env | Efeito |
|---|---|
| `JACKUI_PPROF_ENABLED=1` | registra `/debug/pprof/*` |
| `JACKUI_PPROF_TOKEN=<token longo>` | autentica via `Authorization: Bearer` ou `?token=` |

Sem `JACKUI_PPROF_TOKEN` mas com a auth JWT ligada, o endpoint cai no **JWT de admin**.
Sem token **e** sem auth não há identidade para checar: as rotas **não são registradas**
(fica um log explicando), em vez de abrirem um dump de memória para a rede.

```bash
# heap ao vivo
go tool pprof -http=:8080 'http://jackui:8989/debug/pprof/heap?token=<TOKEN>'
# 30s de CPU
go tool pprof 'http://jackui:8989/debug/pprof/profile?seconds=30&token=<TOKEN>'
# goroutines travadas (o caso clássico do teardown com VPN caída)
curl -s 'http://jackui:8989/debug/pprof/goroutine?debug=2&token=<TOKEN>' | head -50
```

O `?token=` na query existe porque o `go tool pprof` busca a URL direto, sem header.
Ele **não** é o media token da auth (`isMediaPath` não cobre `/debug/`) — é o token
estático dedicado ao profiling. Desligue depois da investigação.

## Benchmarks no CI

Job `bench` (`.github/workflows/ci.yml`), **informativo**: runner compartilhado é
barulhento demais para virar gate, então ele só falha se um benchmark parar de
compilar ou entrar em panic — nunca por regressão de número.

- Descobre sozinho os pacotes com `func Benchmark` (nada de lista hardcoded).
- Em PR, roda também o **merge base** no mesmo runner e publica o delta via
  `benchstat` no step summary. Comparar contra o número de outra máquina/outro dia
  não significaria nada.
- `new.txt`/`old.txt` sobem como artefato (`jackui-benchmarks`, 14 dias).

Rodando local:

```bash
go test -run '^$' -bench . -benchmem -count 6 ./internal/downloads/ | tee new.txt
benchstat old.txt new.txt
```

Os benchmarks atuais cobrem o poll de downloads (`BenchmarkStoreList` em 100/1000/5000
linhas, `BenchmarkMarshalDownloadsList`) e `BenchmarkSubtitlesSearch`. São
self-contained (SQLite in-memory) — nenhum precisa de Postgres nem de rede.

## Smart playback validation

A Play starts a logical playback on the serving node. Torrent playback uses
`/api/stream/playback`. Library playback uses `/api/local/playback` so an edge
relay sends control and media to the same primary. The opaque playback ID is
a correlation key. Owner identity comes from the authenticated request.
Only the first admission of an explicit Play can replace an older playback
owned by that account. Autoplay can use a free slot. A displaced player
must request a fresh ID to resume. Legacy and unauthenticated clients keep
their existing playback URLs without explicit priority.

The player preferences are automatic, direct only and compatibility.
Direct playback bypasses HLS quotas. Each running or starting HLS rendition
still consumes a session, including stream copy. Count sessions separately
from viewers. A remux preserves the video bitstream and uses real segment
durations. The finite VOD fast path is limited to complete sources up to
64 MiB and 180 seconds with no scaling. Longer VOD retains keyframe-aligned
transcoding for immediate random access. Do not infer encoder cost from
the presence of an HLS playlist.

### Measurements

Run `scripts/playback-capacity.sh "$DOCKER_CONTEXT" cpu` or use `nvidia` for
a Docker daemon with NVIDIA runtime support. The script reads the deployed
image ID and CPU and memory limits, then starts a separate temporary
container with synthetic input, no network, and no production volumes.
Schedule it during idle time. It checks for FFmpeg before starting, but
concurrent activity can change during a run. The test uses a shared host
and the GPU is not isolated. Stop on resource contention.

The 12-second 720p24 sample measures three rounds for each concurrency
level. Wall time includes startup. CPU demand is aggregate CPU time divided
by 12 media seconds and the CPU quota. Values over 100% mean the workload
requires more CPU than the real-time budget. Peak memory is the cgroup
high-water mark across the run, including fixture generation. The test
does not measure VRAM, HTTP, file availability or browser playback.
An encoder failure invalidates that level. Do not change limits from
this microbenchmark alone.

For release qualification, use the target image in a disposable stack
with the target quotas, unique playback IDs, stable local fixtures and a
controlled incomplete torrent. Run three ten-minute trials per level and
a 30-minute soak at the highest passing level. Include H.264 and HEVC at
720p, 1080p and 2160p, native WebKit and hls.js, multiple accounts,
switching audio, forward and backward seek, pause and cross-device resume.
Check the HTTP response, decoded audio/video, actual encoder arguments,
session count, CPU, cgroup memory and GPU encoder, decoder and memory usage.
Require at least 15% CPU and memory headroom, 1.1x encoding speed, p95
first playing event under 8s on available sources, less than 1% buffering
and zero unexpected errors, restarts or leaked encoders. Select the lowest
passing ceiling across required scenarios, keeping the current limit when
there is insufficient evidence. Never write environment-specific values
into the compose defaults.

For the first 24 hours after rollout compare by scrape target against a
matching baseline. Use the following Prometheus queries alongside request
errors, probe failures, FFmpeg exits, CPU throttling and GPU telemetry.

- `histogram_quantile(0.95, sum by (instance,transport,le) (rate(jackui_player_delay_seconds_bucket{event="first_frame"}[15m])))`
- `sum by (instance,transport) (increase(jackui_player_delay_seconds_sum{event="buffer"}[1h]))`
- `sum by (instance,event) (increase(jackui_hls_admission_events_total[1h]))`
- `sum by (instance,decode) (increase(jackui_hls_sessions_started_total[1h]))`

Browser timing samples are best effort via the diagnostic route on the
web entry node. The first sample measures loadstart to playing. Buffer
samples cover completed waits after playback starts. Failed starts and
abandoned waits need separate error counts. Restore the prior image and
limits if playback failures rise, other owners lose sessions or resources
exceed their budgets. No database migration is required.
