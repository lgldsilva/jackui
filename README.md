# JackUI

**Self-hosted torrent streaming and media management**

Search configured indexers, start watching before a torrent finishes downloading, and let JackUI transcode incompatible codecs for your browser. The Go backend includes the React interface in one deployable binary.

[![Release](https://img.shields.io/github/v/release/lgldsilva/jackui?label=release)](https://github.com/lgldsilva/jackui/releases)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
![Go](https://img.shields.io/badge/Go-1.27+-00ADD8)
![Docker](https://img.shields.io/badge/Docker-supported-2496ED)

> JackUI started as a visual interface for Jackett and is now an independent media server. It is not affiliated with or endorsed by [Jackett](https://github.com/Jackett/Jackett).

## Why JackUI

- **Stream while downloading**: Range requests and a piece cache let playback start before the torrent is complete.
- **Adaptive playback**: direct play or on-demand ffmpeg transcoding with CPU, NVIDIA NVENC, VAAPI, or QSV.
- **Safari-ready HLS**: compatible HLS playback, including VOD seeking and subtitle/audio tracks.
- **Complete library workflow**: downloads, seeding, local mounts, playlists, watch history, recommendations, watchlists, and music playback.
- **Indexer and provider integrations**: Jackett, TMDB, OpenSubtitles, optional AI title cleanup, ntfy notifications, and Transmission-RPC for `*arr` applications.
- **One containerized stack**: React UI, Go API, PostgreSQL state, and ffmpeg in Docker images for amd64 and arm64.

## Screenshots

Screenshots will be added here as the UI evolves.

## Quick start

### Docker

JackUI requires PostgreSQL and a configured search backend such as Jackett.

1. Create a local directory and copy the example configuration:

```bash
mkdir -p data/{config,streams,postgres,downloads,library}
cp config.yaml.example data/config/config.yaml
```

2. Create `compose.yaml`:

```yaml
services:
  postgres:
    image: postgres:16-alpine
    restart: unless-stopped
    environment:
      POSTGRES_DB: jackui
      POSTGRES_USER: jackui
      POSTGRES_PASSWORD: change-me
    volumes:
      - ./data/postgres:/var/lib/postgresql/data
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U jackui -d jackui"]
      interval: 10s
      timeout: 5s
      retries: 5

  jackui:
    image: ghcr.io/lgldsilva/jackui:latest
    restart: unless-stopped
    depends_on:
      postgres:
        condition: service_healthy
    ports:
      - "8989:8989"
      - "51469:51469/tcp"
      - "51469:51469/udp"
    environment:
      JACKUI_DATABASE_URL: postgres://jackui:change-me@postgres:5432/jackui?sslmode=disable
      JACKUI_STREAM_DIR: /data/streams
      JACKUI_DOWNLOAD_DIR: /data/downloads
      JACKUI_SHARED_DIR: /data/library
      JACKUI_AUTH_ENABLED: "1"
      JACKUI_ADMIN_USERNAME: admin
      JACKUI_ADMIN_PASSWORD: change-this-password
      JACKUI_JWT_SECRET: replace-with-at-least-32-random-characters
      JACKETT_URL: http://host.docker.internal:9117
      JACKETT_API_KEY: replace-me
    volumes:
      - ./data/config/config.yaml:/app/config.yaml
      - ./data/streams:/data/streams
      - ./data/downloads:/data/downloads
      - ./data/library:/data/library
```

On Linux, add `extra_hosts: ["host.docker.internal:host-gateway"]` to the JackUI service if Jackett runs outside Docker.

3. Start the stack:

```bash
docker compose up -d
```

Open <http://localhost:8989> and configure the remaining providers in **Settings**.

For a release-specific, reproducible image, replace `latest` with a tag such as `v0.100.0`.

### Development

Requirements: Go 1.27+, Node.js 20.19+, PostgreSQL, and ffmpeg.

```bash
git clone https://github.com/lgldsilva/jackui.git
cd jackui
npm ci
npm run build:frontend

make dev-backend
# in a second terminal
make dev-frontend
```

Open <http://localhost:5173>. The Vite server proxies API traffic to the Go server on port `8989`.

Use `make test` for the Go suite. Frontend tests and Electron tests are available through `npm run test` in `web/` and `npm run test:electron` from the repository root.

## Features

### Playback

- Progressive HTTP streaming with HTTP Range support
- Hardware and software transcoding with HLS fallback
- FFmpeg subtitle extraction and external subtitles
- Gapless music playback, playlists, artwork, chapters, and media controls
- Safari/iOS native HLS and configurable VOD seeking
- Low-footprint session cleanup and bounded concurrent HLS sessions

### Content and library

- Jackett-powered search and torrent details
- Swarm health, tracker scrapes, and per-torrent artwork
- Download queue with priorities, categories, scheduling, and auto-seeding
- Continue Watching, favorites, watchlists, and recommendations
- Browser for configured local mounts with per-user subpaths
- Promotion of local/downloaded media into the shared library

### Integrations

- TMDB and OMDb metadata
- OpenSubtitles and embedded/sidecar subtitles
- Optional OpenAI-compatible title cleanup with Groq, OpenRouter, Gemini, OpenCode, or Ollama
- ntfy watchlist notifications
- Transmission-RPC compatibility for Sonarr, Radarr, Prowlarr, and similar tools
- Electron desktop wrapper with tray, magnet links, and native downloads

### Operations

- JWT authentication, roles, MFA/passkeys, OAuth/OIDC, and refresh-token rotation
- PostgreSQL-backed application state
- Prometheus metrics and optional pprof endpoints
- Structured JSON logs and request IDs
- Bandwidth schedules and configurable peer/resource limits
- Docker images for CPU, NVIDIA NVENC, and AMD/Intel VAAPI workloads

## Core configuration

Runtime configuration is read from `config.yaml`, with environment variables taking precedence.

| Variable | Default | Purpose |
|---|---:|---|
| `JACKUI_DATABASE_URL` | — | PostgreSQL DSN; required |
| `JACKUI_PORT` | `8989` | HTTP listen port |
| `JACKETT_URL` | `http://localhost:9117` | Jackett base URL |
| `JACKETT_API_KEY` | — | Jackett API key |
| `JACKUI_STREAM_DIR` | `/data/streams` | Torrent piece cache and transcode temporary files |
| `JACKUI_DOWNLOAD_DIR` | — | Completed download destination |
| `JACKUI_SHARED_DIR` | — | Shared library destination |
| `JACKUI_AUTH_ENABLED` | `1` | Enable JWT authentication |
| `JACKUI_ADMIN_PASSWORD` | — | Initial/admin password |
| `JACKUI_JWT_SECRET` | — | JWT signing secret; required with authentication |
| `TMDB_API_KEY` | — | TMDB posters and metadata |
| `OMDB_API_KEY` | — | IMDb ratings |
| `JACKUI_MAX_GPU_TRANSCODES` | `3` | Concurrent GPU decoder limit |
| `JACKUI_EXTERNAL_MOUNTS` | — | Comma-separated browsable mounts |

Start from [.env.example](.env.example) and [config.yaml.example](config.yaml.example). See [docs/PERFORMANCE.md](docs/PERFORMANCE.md) for resource tuning and [docs/RCLONE.md](docs/RCLONE.md) for remote-mount streaming.

## Deployment

The repository includes CPU, NVIDIA, and VAAPI Docker builds. GPU variants can use a GPU automatically or together with an optional gluetun VPN overlay.

```bash
make help
make deploy-auto
make deploy-auto-vpn
```

Deployment targets require Docker access and SSH configuration in `.env`. The production compose is maintained separately on the server; changes to environment variables in the repository compose do not automatically update an existing server-side compose.

For available container tags and CI/release behavior, see [docs/CICD.md](docs/CICD.md).

## Architecture

```text
Browser / Electron
        │
        ▼
React UI ── HTTP APIs ── Gin server
                            │
             ┌──────────────┼──────────────┐
             ▼              ▼              ▼
        PostgreSQL  anacrolix/torrent  ffmpeg/HLS
             │              │              │
             └── application state and media pipeline
```

The canonical implementation map is in [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

## Security

- Authentication is enabled by default.
- Explicit opt-out requires both `JACKUI_AUTH_ENABLED=0` and `JACKUI_ALLOW_INSECURE_AUTH=1`.
- Torrent and tracker network fetches use SSRF protections.
- Configured mount paths are restricted to approved directories.
- The Transmission-RPC provider is opt-in.
- `/debug/pprof` is opt-in and protected.
- Prometheus metrics require an admin JWT or configured metrics token.

JackUI is intended for a trusted home or private-network environment. Before exposing it publicly, place it behind an authenticated reverse proxy.

## Documentation

| Topic | Document |
|---|---|
| Architecture | [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) |
| Design decisions | [docs/design-decisions.md](docs/design-decisions.md) |
| Docker and releases | [docs/CICD.md](docs/CICD.md) |
| Sonarr/Radarr/Prowlarr | [docs/TRANSMISSION_RPC.md](docs/TRANSMISSION_RPC.md) |
| rclone mounts | [docs/RCLONE.md](docs/RCLONE.md) |
| Performance | [docs/PERFORMANCE.md](docs/PERFORMANCE.md) |
| Contributing | [CONTRIBUTING.md](CONTRIBUTING.md) |
| Security policy | [SECURITY.md](SECURITY.md) |

## Legal

JackUI is a neutral torrent search and streaming tool. It does not provide indexers, trackers, or media content. You are responsible for how you use it and must comply with applicable laws and the rights of content owners.

## License

Released under the [MIT License](LICENSE). Third-party license notices are in [THIRD_PARTY-LICENSES.md](THIRD_PARTY-LICENSES.md).
