---
title: OpenCode Go uses Console device OAuth and v2 inference bases
author: Aw338WoWmUI
date: 2026-12-27
branch: feat/opencode-go-oauth
id: l-e71b1698
scope: repo
status: active
src: agent
touches:
  - internal/api/handlers/management/auth_files.go
  - internal/api/handlers/management/auth_files_v8.go
  - internal/registry/model_definitions.go
  - sdk/auth/credential_registry_test.go
  - sdk/auth/file_metadata.go
  - sdk/auth/providers.go
  - sdk/auth/refresh_registry.go
  - sdk/cliproxy/auth/conductor_execution.go
  - sdk/cliproxy/service_executors.go
  - sdk/cliproxy/service_models.go
---

## Decided
- OpenCode Go in CLIProxyAPI signs in with Console device OAuth (`client_id=opencode-cli`, `supports_org_scope=true`) and stores `oc_at_` access tokens. Legacy `oc_sk_` / `sk-` API keys and `/zen/go/v1` are not the login path.
- Inference uses the v2 protocol bases: chat `https://opencode.ai/inference/go/openai/v1`, messages `.../anthropic/v1`, Gemini `.../google/v1beta`. Catalog and usage stay on `/inference/go/v1/models` and `/inference/go/v1/usage`.
- Requests send `Authorization: Bearer <access_token>`, `x-org-id`, and a stable `x-opencode-session`.

## Tried and ruled out
- Installing the store plugin `opencode-go-cliproxyapi`: it still asks for API keys and defaults to the legacy `zen/go` base.
- Treating Console OAuth as interchangeable with a pasted Go key: the usage docs still mention keys, but v2 Console sign-in is the account path OpenClaw and OpenCode now use.

## Watch out
- `http.Header.Get` misses non-canonical keys such as `x-opencode-session` in tests; look the header up case-insensitively.
- Catalog `recommended_api=embeddings|systemone` must be skipped before defaulting unknown APIs to chat-completions.

In the code:
- `internal/auth/opencodego/`
- `internal/runtime/executor/opencode_go_executor.go`
- Management login: `POST/GET /v8/management/oauth/auth-url?provider=opencode-go`
