# Protocol Specifications (Clean-Room)

This directory documents network protocols in plain technical terms for clean-room interoperability.

## Workflow
1. Enable `CAPTURE_MODE=true` in local `.env` (never in production) while testing against `127.0.0.1:8080`.
2. Inspect sanitized request records written to `logs/captures/` (gitignored).
3. Document each discovered endpoint, HTTP method, headers, and payload schema in this directory.
4. Never commit copyrighted data tables, proprietary keys, client binaries, or raw client captures.

## Documents
- [phase1-core.md](phase1-core.md) — Core REST, RCS, Cloud Save, and Exient Nebula endpoint specifications.
