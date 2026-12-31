---
title: VM 105 runs 9 native plugins and stores client keys in access.api-keys
author: Aw338WoWmUI
date: 2026-12-31
branch: main
id: l-3367b84b
scope: repo
status: active
src: agent
touches:
  - internal/api/handlers/management/auth_files.go
---

## Decided
- VM 105 (`/opt/cliproxy`) baseline is 9 native plugins, not 10: `priority-auto-router` was intentionally removed on 2026-12-20 (backup at `backups/priority-auto-router-remove-20261220`, nothing in live `plugins/` or `config.yaml`). Precheck/cutover must assert the 9 visible `.so` files match the 9 `plugins.configs` keys and all 9 register in an isolated container with `-e MANAGEMENT_PASSWORD` (from `.env` `MANAGEMENT_API_KEY`).
- Live fork image builds must come from pushed fork `main` (commit `94de1fc64` build dir was byte-identical to git; `73883131` merged post-v8.1.41 `upstream/dev` plugin model refresh + Claude continuity fix + Gemini compaction trigger).

## Tried and ruled out
- Reading client API keys from top-level `config.yaml` `api-keys`: that key holds provider upstream sections (`gemini`, `codex`, `claude`, `openai-compatibility`). Client bearer keys are `access.api-keys` (list of strings).
- Picking the first `flash` model in `/v1/models` for the post-deploy inference probe: `cursor/...` flash models can return HTTP 429 on quota. Use non-prefixed `gemini-2.5-flash` (verified HTTP 200).

## Watch out
- `/v8/management/credentials/models` returns 400 without `?name=...`; use `/v8/management/plugins` and `/v8/management/config` for liveness/management checks.
- Back up `compose.yaml` and `config.yaml` into `/opt/cliproxy/backups/upgrade-stack-<ts>/` and cut over only `docker compose up -d --no-deps cliproxyapi`; leave Caddy, Postgres, docker-proxy, and `cliproxy-admin-quick-tunnel` running.
