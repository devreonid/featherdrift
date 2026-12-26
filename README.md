# Codename: Featherdrift

An independent, open-source, **clean-room** private server backend (`soapbox-server`) written in Go and PostgreSQL for educational and game preservation purposes.

> **Target Client Version:** Designed and tested against **Angry Birds Go! v1.8.7** (Android `versionCode 226`). Compatibility with other `1.x` client builds may vary.

> **Disclaimer:** This project is an independent clean-room implementation and is **not** affiliated with, endorsed by, or connected to Rovio Entertainment, Exient, or any copyright holders. No copyrighted game binaries, assets, client patches, proprietary keys, or extracted data tables are included in this repository.

## Core Capabilities

- **Identity & Cross-Device Account Sync**: Rovio Cloud Services (`/identity/2.0/*`) and REST authentication (`/api/v1/auth/*`) supporting guest device provisioning, salted SHA-256 session tokens, and email/password registration, login, and guest-to-account upgrades for cross-device save continuity.
- **Cloud Saves & Weekly Tournament**: Persistent PostgreSQL cloud save storage (`/storage/1.0/state`, `/storage/1.0/friendState`, `/api/v1/saves/*`) with optimistic `ETag` concurrency and social rival state lookup.
- **Exient Nebula Multiplayer & Messaging**: Persistent `playerapi`, `teamapi` (team creation, search, rankings, private invites/join requests, external IDs, and Captain/Member `PrivateMemberID`/`AuthID` authorization), `leaderboards`, `cloudstorage` (on-demand ghost storage), `messagingserver` (invites, gifts, read receipts), and optional `XN-HMAC-SHA256` request signature verification.
- **Remote Config, Catalog, Assets & Announcements**: File-backed session configuration, product catalog, static asset metadata/serving, and persistent Skynest actor messaging with configurable server announcements.
- **Social & Friend Discovery**: Local social graph endpoints (`/identity/2.0/friends`, `/fb/v2.0/*`) supporting both real PostgreSQL players and optional dummy rivals.
- **Operational Hardening & Maintenance**: Per-IP token-bucket rate limiting, bounded request bodies, redacted structured JSON logging, `/healthz` and `/readyz` probes, strict production secret validation, and periodic PostgreSQL cleanup of expired sessions, invites, and old messages.

## Tech Stack

- **Server**: Go (`net/http`, `chi`, `pgx`)
- **Database**: PostgreSQL 16 with Goose SQL migrations
- **Deployment**: Docker & Docker Compose (plus an optional `mitmproxy` capture profile)

## Documentation

- [Hosting & Usage Guide](docs/hosting-guide.md) — Setup, environment configuration, HTTPS reverse proxy hosting, and local development.
- [Protocol Specifications](docs/protocol/README.md) — Clean-room endpoint and payload documentation.

## License

Licensed under the [MIT License](LICENSE).
