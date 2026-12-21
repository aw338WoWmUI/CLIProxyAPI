---
title: Codex inline-image scan must read leaf fields after the doc tree splits
author: Aw338WoWmUI
date: 2026-12-21
branch: release/v8.1.33-20261221
id: l-1781ab6e
scope: repo
status: active
src: agent
touches:
  - internal/runtime/executor/helps/codex_inline_images.go
  - internal/runtime/executor/codex_executor_request.go
  - internal/runtime/executor/codex_large_input_alloc_test.go
---

## Decided
- Keep fork Codex inline-image compaction ahead of payload rules when merging official tags that add doc-native request translation.
- After input ID sanitization or other edits split the ojson tree, scan images by leaf paths such as `input.N.content.M.image_url`. Do not call `doc.Get("input")`, `Array()`, or `doc.Get("input.N")` on that path: reconstructing a split item copies multi-megabyte data URLs and breaks the upstream single-serialization budget.

## Tried and ruled out
- Walking `input` by index but still calling `doc.Get("input.N")`: Execute stayed under budget, but ExecuteStream and websocket prep allocated about 12 MiB for a 4 MiB image after sanitization dropped an overlong reasoning item.
- Disabling compaction: the allocation tests passed, but that drops the fork Desktop screenshot compaction.

## Watch out
- `TestCodexResponsesSingleSerializationAvoidsDoubleImageCopy` is the merge gate for this interaction. The AIStudio `stream_end` conductor timeout remains a pre-existing flake on official v8.1.33 and fork v8.1.32.

In the code:
- `internal/runtime/executor/helps/codex_inline_images.go` `CompactCodexInlineImagesDoc`
- `internal/runtime/executor/codex_executor_request.go` `finalizeCodexPayloadDoc`
- `internal/runtime/executor/codex_large_input_alloc_test.go`
