---
title: Keep Cloud Code and SIWC overlays when deploying OpenCode Go
author: Aw338WoWmUI
date: 2026-12-27
branch: feat/opencode-go-oauth
id: l-ddb81385
scope: repo
status: active
src: agent
touches:
  - internal/api/handlers/management/auth_files.go
  - internal/api/handlers/management/auth_files_v8.go
  - internal/api/handlers/management/oauth_siwc.go
  - internal/api/handlers/management/oauth_siwc_test.go
  - internal/api/server_routes.go
  - internal/registry/model_definitions.go
  - sdk/auth/credential_registry_test.go
  - sdk/auth/file_metadata.go
  - sdk/auth/providers.go
  - sdk/auth/refresh_registry.go
---

## Decided
- Live VM 105 image `local/cliproxyapi:v8.1.38-cloudcode-catalog` includes uncommitted Cloud Code and SIWC overlays that the clean `release/v8.1.38-20261226` worktree does not. Any OpenCode Go deploy must copy `internal/api/antigravity_cloudcode.go`, the `/v1internal:method` route, and the SIWC rebind sources from the live build before recreating `cliproxyapi`.
- Isolated precheck must pass `MANAGEMENT_PASSWORD`; without it, `/v8/management/*` returns 404 even with a bearer key.

## Tried and ruled out
- Building the OpenCode Go branch as-is: that would drop `/v1internal:method` and the live SIWC rebind behavior.
- Treating a precheck management 404 as a missing OpenCode route. The same 404 happened for Kimi until the management password env was set.

## Watch out
- Console device login for this account stored a session access token, and Go inference plus `/inference/go/v1/usage` accepted it. Do not require an `oc_at_` prefix.
- A tiny `max_tokens` can be consumed by reasoning and return empty `content` even when the Go request succeeds.

In the code:
- Live build overlay source `/opt/cliproxy/builds/release-774331e9-cloudcode`
- Live image after deploy `local/cliproxyapi:v8.1.38-opencode-go`
- Panel mount `/opt/cliproxy/builds/panel-opencode-go-oauth/management.html`
