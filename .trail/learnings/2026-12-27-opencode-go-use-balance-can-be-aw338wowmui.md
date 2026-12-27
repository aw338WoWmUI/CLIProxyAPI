---
title: OpenCode Go Use balance can be read with Console OAuth but writes are forbidden
author: Aw338WoWmUI
date: 2026-12-27
branch: feat/opencode-go-oauth
id: l-2af110d6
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
- Management Center can read OpenCode Go `useBalance` and workspace balance with the stored Console device token (`GET /console/api/go/status` and `GET /console/api/billing/status`, both requiring `x-org-id`).
- The same token cannot change the setting: `PATCH /console/api/go/subscription/settings` with `{"useBalance":...}` returns HTTP 403 `{"_tag":"Forbidden"}`. A logged-in Console browser session can PATCH the same endpoint.
- The panel therefore shows the live On/Off state and a link to the Console Go page, and does not offer a Codex-style save that would fail.

## Tried and ruled out
- Retrying the PATCH with Origin/Referer, PUT, or POST: still 403 or 404.
- Treating this like Codex credit overage writes: ChatGPT accepts the account-setting PATCH; OpenCode Console rejects the CLI/device token for billing mutations.

## Watch out
- Console APIs return `org_required` unless `x-org-id` is sent.
- Docker file bind-mounts keep the old inode if `install` replaces `management.html`; restart the container or overwrite the existing file in place.
- Public usage `GET /inference/go/v1/usage` does not include `useBalance`.

In the code:
- Console read: `https://opencode.ai/console/api/go/status`
- Console write: `PATCH https://opencode.ai/console/api/go/subscription/settings`
- Live credential prefix is a Console session token, not a legacy `oc_sk_` key.
