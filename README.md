# JackUI

**Your self-hosted media server for torrents and local libraries.**

JackUI lets you search your configured indexers, stream a torrent while it downloads, and manage your media library from the same interface. The server combines a Go API, a React web app, a PostgreSQL database, and FFmpeg. It runs on Linux amd64 and arm64 using Docker, with optional GPU acceleration and a desktop companion.

[![Release](https://img.shields.io/github/v/release/lgldsilva/jackui?label=release)](https://github.com/lgldsilva/jackui/releases)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

[Get started](#quick-start) · [Features](#features) · [Configuration](#configuration) · [Documentation](#documentation) · [Releases](https://github.com/lgldsilva/jackui/releases)

## Features

- **Watch as you download:** progressive HTTP range streaming and piece caching without waiting for the complete torrent.
- **Play on your devices:** direct playback when supported, FFmpeg transcoding otherwise, HLS for Safari/iOS, audio and subtitle tracks, and remote-control TV navigation.
- **Manage your media:** a unified transfer queue, file selection and previews, seeding, local and remote mounts, playlists, watch history, favourites, and watchlists.
- **Connect your tools:** Jackett indexers, TMDB/OMDb, OpenSubtitles, optional AI title identification, ntfy, and optional Transmission-RPC for Sonarr/Radarr.
- **Control your server:** user authentication, roles and access controls, bandwidth schedules, peer limits, and optional GPU acceleration.

JackUI provides neither media nor indexers. Configure your own sources and use content you have the right to access.

## Quick start

The following creates a fresh, single-node **CPU** installation with PostgreSQL. It uses the published image, not a local build. The web UI listens on the Docker host's loopback address; PostgreSQL is not published. The TCP/UDP peer ports are separate from the web UI.

### 1. Prepare a release and credentials

You need Docker Engine with the Compose v2 plugin (or Docker Desktop), Git, OpenSSL, and an accessible Jackett instance with an API key. The examples use a Bash-compatible shell.

Choose a published version from [Releases](https://github.com/lgldsilva/jackui/releases). The image tag and configuration checkout must be the **same version**. For example:

```bash
JACKUI_VERSION=v0.132.0
git clone --depth 1 --branch "$JACKUI_VERSION" https://github.com/lgldsilva/jackui.git jackui-quickstart
cd jackui-quickstart
mkdir -p quickstart/data/{streams,downloads,library}
cp config.yaml.example quickstart/data/config.yaml
cd quickstart

# Generate unique, URL-safe secrets for this new installation.
umask 077
{
  printf 'JACKUI_VERSION=%s\n' "$JACKUI_VERSION"
  printf 'POSTGRES_PASSWORD=%s\n' "$(openssl rand -hex 32)"
  printf 'JACKUI_ADMIN_PASSWORD=%s\n' "$(openssl rand -hex 32)"
  printf 'JACKUI_JWT_SECRET=%s\n' "$(openssl rand -hex 32)"
  printf 'JACKETT_URL=http://host.docker.internal:9117\n'
  printf 'JACKETT_API_KEY=\n'
} > .env
```

Edit `.env` privately and fill in `JACKETT_API_KEY`. The default URL assumes Jackett is reachable from Docker via the host; if yours is elsewhere, set its reachable URL. A service listening only on the host's loopback may need its own network configuration. Do not expose Jackett publicly just to make this work.

Keep the generated credentials in a password manager. Do not commit `.env`, the runtime config, or data. The database password is hex so it needs no URL encoding; if you replace it, keep it URL-safe. The optional download-client examples in `data/config.yaml` are not needed for the built-in torrent engine; remove them or configure your own clients before using those integrations.

### 2. Create the Compose file

Save this as `compose.yaml` inside the new `quickstart` directory (alongside `.env`):

```yaml
services:
  postgres:
    image: postgres:16-alpine
    restart: unless-stopped
    stop_grace_period: 30s
    environment:
      POSTGRES_DB: jackui
      POSTGRES_USER: jackui
      POSTGRES_PASSWORD: "${POSTGRES_PASSWORD:?set POSTGRES_PASSWORD in .env}"
    volumes:
      - postgres-data:/var/lib/postgresql/data
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U jackui -d jackui"]
      interval: 5s
      timeout: 5s
      retries: 10

  jackui:
    image: ghcr.io/lgldsilva/jackui:${JACKUI_VERSION:?set JACKUI_VERSION in .env}
    command: ["/data/config.yaml"]
    restart: unless-stopped
    stop_grace_period: 75s
    depends_on:
      postgres:
        condition: service_healthy
    ports:
      - "127.0.0.1:8989:8989" # Web UI / API
      - "51469:51469/tcp"    # BitTorrent peers
      - "51469:51469/udp"    # BitTorrent / DHT
    extra_hosts:
      - "host.docker.internal:host-gateway"
    environment:
      JACKUI_DATABASE_URL: "postgres://jackui:${POSTGRES_PASSWORD:?set POSTGRES_PASSWORD in .env}@postgres:5432/jackui?sslmode=disable"
      JACKUI_PORT: "8989"
      TZ: America/Sao_Paulo
      JACKUI_STREAM_DIR: /data/streams
      JACKUI_DOWNLOAD_DIR: /data/downloads
      JACKUI_SHARED_DIR: /data/library
      JACKUI_AUTH_ENABLED: "1"
      JACKUI_ADMIN_USERNAME: admin
      JACKUI_ADMIN_PASSWORD: "${JACKUI_ADMIN_PASSWORD:?set JACKUI_ADMIN_PASSWORD in .env}"
      JACKUI_JWT_SECRET: "${JACKUI_JWT_SECRET:?set JACKUI_JWT_SECRET in .env}"
      JACKETT_URL: "${JACKETT_URL:?set JACKETT_URL in .env}"
      JACKETT_API_KEY: "${JACKETT_API_KEY:?set JACKETT_API_KEY in .env}"
    volumes:
      - ./data:/data

volumes:
  postgres-data:
```

### 3. Start and sign in

Run these commands from the new `quickstart` directory. The image runs JackUI as UID/GID 1000. The one-time initialization gives that account access to the fresh data directory; it doesn't change ownership of other host files.

```bash
docker compose config --quiet
docker compose pull
docker compose run --rm --no-deps --user 0 --entrypoint sh jackui -c \
  'chown 1000:1000 /data /data/config.yaml /data/streams /data/downloads /data/library &&
   chmod 700 /data /data/streams /data/downloads /data/library &&
   chmod 600 /data/config.yaml'
docker compose up -d --wait
docker compose ps
```

Open <http://localhost:8989> **on the Docker host** and sign in as `admin` using the generated `JACKUI_ADMIN_PASSWORD` in your private `.env`. Then verify your Jackett connection in Settings and configure any optional integrations.

For a remote Docker host, keep the UI bound to loopback and use an authorized SSH tunnel or a trusted HTTPS reverse proxy (see [Security](#security)). Do not disable authentication to troubleshoot a connection.

### 4. Maintain your installation

| Task | Command (from `quickstart`) |
|---|---|
| Check health and status | `docker compose ps` |
| View application logs | `docker compose logs --tail=100 jackui` |
| Stop, preserving data | `docker compose down` |
| Start again | `docker compose up -d --wait` |

Back up PostgreSQL with a consistent database dump and separately back up `.env`, configuration and any media you need to retain. The named database volume and `data/` directory survive a normal `docker compose down`. Do **not** use `down --volumes` unless you intend to erase the database.

Before upgrading, read the release notes, take a tested backup, and check configuration changes for the target release. Update `JACKUI_VERSION` to that release, pull the image and start the stack. Preserve your existing config; merge new settings rather than copying over it. See [CI/CD and schema rollback](docs/CICD.md) for multi-node and GPU deployment.

## Configuration

Runtime settings come from the YAML file; environment variables take precedence. The quick start points JackUI at `/data/config.yaml` so settings can persist in the mounted directory. Variables in the Compose environment should be changed in `.env`/Compose rather than relying on a Settings change to override them.

| Setting | Purpose |
|---|---|
| `JACKUI_DATABASE_URL` | Required PostgreSQL connection string |
| `JACKUI_PORT` | HTTP port (default 8989) |
| `JACKETT_URL`, `JACKETT_API_KEY` | Search backend |
| `JACKUI_STREAM_DIR`, `JACKUI_DOWNLOAD_DIR`, `JACKUI_SHARED_DIR` | Cache, downloads and shared library |
| `JACKUI_AUTH_ENABLED`, `JACKUI_ADMIN_USERNAME`, `JACKUI_ADMIN_PASSWORD`, `JACKUI_JWT_SECRET` | Authentication and initial administrator |
| `JACKUI_EXTERNAL_MOUNTS` | Browsable media mounts |
| `TMDB_API_KEY`, `OMDB_API_KEY` | Optional metadata providers |
| `JACKUI_MAX_GPU_TRANSCODES` | Concurrent GPU transcodes |
| `JACKUI_BASE_URL` | External URL (required for passkeys) |
| `JACKUI_ALLOWED_ORIGINS`, `JACKUI_FRAME_ANCESTORS` | Explicit browser-origin and embedding policy |

See the release-matched [environment examples](.env.example) and [YAML configuration](config.yaml.example) for the full set of options. Do not copy the repository's production-oriented Compose files into this installation unchanged: they expect additional networks and mounts.

### Deployment options

| Option | Image | Platform |
|---|---|---|
| CPU | `ghcr.io/lgldsilva/jackui:<version>` | Linux amd64 / arm64 |
| NVIDIA NVENC | `ghcr.io/lgldsilva/jackui:<version>-nvidia` | Linux amd64 (compatible releases) |
| Intel/AMD VAAPI or Intel QSV | Hardware-specific build/overlay; see deployment targets | Compatible Linux hosts |

GPU acceleration also needs the appropriate host drivers and container access to the device. See [CI/CD](docs/CICD.md) and [performance tuning](docs/PERFORMANCE.md). For a local development build, `make help` lists the available targets.

## Security

JackUI is designed for a trusted home or private-network environment. Authentication is on by default. The quick start exposes only the web UI on loopback, keeps the database on the internal Compose network, and requires non-empty secrets before startup. The peer port serves a different protocol and is intentionally published separately.

- If exposing the UI, use HTTPS and an authenticated reverse proxy. Configure `JACKUI_BASE_URL`, trusted proxies, and allowed origins for the actual host.
- Authentication cannot be disabled without the explicit insecure opt-out; leave it enabled.
- Server-side torrent/tracker fetches have SSRF protections, and configured mount paths are restricted.
- The Transmission RPC and profiling endpoints are opt-in; metrics require authentication.

See [SECURITY.md](SECURITY.md) for browser protections, embedding, and reporting security issues.

## Architecture

```text
Browser / desktop app
          │ HTTP / HLS
          ▼
    React UI + Go API
          │
          ├── PostgreSQL (application state)
          ├── BitTorrent engine (pieces, downloads, seeding)
          └── FFmpeg / filesystem / configured providers
```

The web app is embedded in the server binary. See [architecture](docs/ARCHITECTURE.md) and [design decisions](docs/design-decisions.md) for implementation details.

## Development

For local development use Go 1.27.5 or newer, Node.js 24, PostgreSQL and FFmpeg. Create a separate local database and set `JACKUI_DATABASE_URL` to its connection string.

```bash
git clone https://github.com/lgldsilva/jackui.git
cd jackui
npm --prefix web ci
npm run build:frontend

make dev-backend
# In a second terminal:
make dev-frontend
```

Open <http://localhost:5173>; Vite proxies API requests to the Go server on port 8989.

Stop the development backend before running `make test`. **Use a separate disposable database** for `JACKUI_TEST_DATABASE_URL`; the test role needs `CREATEDB` because each test process creates its own database, and later runs clean up databases from finished processes. Run `npm --prefix web test` for frontend tests, and `npm ci` followed by `npm run test:electron` for desktop tests. See [CONTRIBUTING.md](CONTRIBUTING.md) for the repository quality gates.

## Documentation

| Topic | Guide |
|---|---|
| Development and contributions | [CONTRIBUTING.md](CONTRIBUTING.md) |
| Releases, Docker, CI and rollback | [CI/CD](docs/CICD.md) |
| Architecture | [Architecture](docs/ARCHITECTURE.md) |
| Performance and hardware | [Performance](docs/PERFORMANCE.md) |
| TV remote navigation | [TV mode](docs/TV_MODE.md) |
| Download manager | [Transfer management](docs/download-manager-qbittorrent.md) |
| Watch folders | [Watch-folder intake](docs/WATCH_FOLDER.md) |
| Assistant chat | [Chat page](docs/CHAT.md) |
| Drive publication and seeding | [Drive packs](docs/drive-pack-seeding.md) |
| Remote mounts | [rclone](docs/RCLONE.md) |
| Sonarr, Radarr and Prowlarr | [Transmission RPC](docs/TRANSMISSION_RPC.md) |
| Security and browser protection | [SECURITY.md](SECURITY.md) |

## License

[MIT](LICENSE). Third-party notices: [THIRD_PARTY-LICENSES.md](THIRD_PARTY-LICENSES.md).

JackUI started as a visual interface for Jackett and is now an independent media server. It is not affiliated with or endorsed by [Jackett](https://github.com/Jackett/Jackett). You are responsible for using it in accordance with applicable laws and content owners' rights.
