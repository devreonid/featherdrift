# Hosting & Usage Guide

This guide covers running, configuring, and operating `soapbox-server` for local development or public HTTPS hosting.

- [Back to Project Overview](../README.md)
- [Protocol Specifications](protocol/README.md)

## Quick Start (Docker Compose)

1. Copy `.env.example` to `.env`:
   ```sh
   cp .env.example .env
   ```
2. Edit `.env` and set strong random values for `POSTGRES_PASSWORD` and `DEVICE_HASH_PEPPER`:
   ```sh
   openssl rand -hex 16   # for POSTGRES_PASSWORD
   openssl rand -hex 32   # for DEVICE_HASH_PEPPER
   ```
3. Start PostgreSQL, run Goose migrations, and start the server:
   ```sh
   docker compose up -d --build
   ```
4. Verify health and readiness:
   - `GET http://127.0.0.1:8080/healthz` -> `{"status":"ok"}`
   - `GET http://127.0.0.1:8080/readyz` -> `{"status":"ready"}`

## Configuration (`.env`)

| Variable | Default | Description |
| :--- | :--- | :--- |
| `APP_ENV` | `development` | Set to `production` for public hosting (enforces strong `DEVICE_HASH_PEPPER` and non-default DB password). |
| `SERVER_BIND_HOST` | `127.0.0.1` | Host interface Docker binds to (`127.0.0.1` behind reverse proxy, `0.0.0.0` for direct LAN). |
| `SERVER_HOST_PORT` | `8080` | Host port mapped to container port `8080`. |
| `PUBLIC_BASE_URL` | *(empty)* | Public origin (e.g. `https://abgo.example.com`). If empty, inferred from `X-Forwarded-Proto` and `Host`. |
| `POSTGRES_PASSWORD` | `changeme` | PostgreSQL password used by Compose (`postgres`, `migrate`, `soapbox-server`). |
| `DEVICE_HASH_PEPPER` | *(dev fallback)* | Secret pepper for hashing device IDs. Required & validated in `production`. |
| `SEED_DUMMY_DATA` | `true` | Seeds dummy teams and dummy social rivals alongside real players (`false` for pure player-only worlds). |
| `SAVE_BLOCK_XXTEA_KEY` | *(empty)* | Optional 32-char hex key if synthesizing dummy rival Weekly Tournament `SaveData` blocks. Real player saves work without it. |
| `RATE_LIMIT_RPS` | `60` | Per-IP sustained requests/second (`0` disables rate limiting). `/healthz` and `/readyz` are exempt. |
| `RATE_LIMIT_BURST` | `120` | Per-IP burst capacity. |
| `NEBULA_ENFORCE_AUTH` | `true` | Enforces Captain/Member `PrivateMemberID`/`AuthID` authorization on Nebula team mutations, private invites, and read receipts. |
| `NEBULA_SIGNING_KEY` | *(empty)* | Optional access key for verifying `XN-HMAC-SHA256` `XNAuthorisation` headers (must be paired with `NEBULA_SIGNING_SECRET`). |
| `NEBULA_SIGNING_SECRET` | *(empty)* | Optional secret key for verifying `XN-HMAC-SHA256` `XNAuthorisation` headers. |
| `CLEANUP_INTERVAL_MINUTES` | `60` | Background PostgreSQL cleanup interval for expired sessions, expired invites, and old messages (`0` disables). |
| `MESSAGE_RETENTION_DAYS` | `30` | Retention window for read Nebula messages and Skynest actor messages before cleanup. |
| `ASSETS_DIR` | `./configs/assets` | Directory holding static files referenced by `configs/examples/assets.json`. |
| `CAPTURE_MODE` | `false` | Logs unknown routes to `CAPTURE_DIR` for protocol research. Keep `false` in production. |

## Production Hosting (HTTPS + Reverse Proxy)

1. Keep `SERVER_BIND_HOST=127.0.0.1` and `APP_ENV=production` in `.env`, and set `PUBLIC_BASE_URL=https://your-domain.com`.
2. Put an HTTPS reverse proxy in front of `127.0.0.1:8080` (see [Caddyfile.example](../Caddyfile.example)).
3. Back up PostgreSQL regularly:
   ```sh
   docker compose exec -T postgres pg_dump -U soapbox soapbox > soapbox_backup.sql
   ```

## Customizing Remote Config, Catalog, Assets & Announcements

All server-driven JSON configuration files live under `CONFIG_DIR` (`configs/examples/` by default):

- `session.json`: Served at `/configuration/1.0/sessions/my` (must be a flat JSON object with primitive values).
- `catalog.json`: Served at `/catalog/3.0/products`.
- `assets.json`: Manifest for `/assets/2.0/asset`, pointing to files inside `ASSETS_DIR` served at `/assets/2.0/files/{name}`.
- `announcements.json`: Server-wide announcements merged into `/messaging/1.0/actor/{handle}/message` when `"enabled": true`.

## Optional Capture Mode (`mitmproxy`)

For local protocol research, you can start the optional `mitmproxy` service using the `capture` profile:
```sh
CAPTURE_MODE=true docker compose --profile capture up -d --build
```
Sanitized unknown-endpoint captures are written to `logs/captures/` (gitignored).

## Local Development (Without Docker for Go)

1. Start PostgreSQL and run migrations:
   ```sh
   docker compose up -d postgres migrate
   ```
2. Run unit tests and start the server:
   ```sh
   go test ./...
   go run ./cmd/server
   ```
