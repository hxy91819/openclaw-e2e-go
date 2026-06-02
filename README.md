# openclaw-e2e-go

External black-box E2E test lane for OpenClaw CLI flows.

## Scope

- Command-level regression checks (spawn `pnpm openclaw ...`)
- Isolated temp `OPENCLAW_HOME` per spec
- Log/assertion checks for expected and forbidden output

## Layout

- `internal/runner`: command execution and capture helpers
- `specs/`: Ginkgo spec suites

## Quick start

```bash
cd /path/to/openclaw-e2e-go
go test ./...
```

Target a specific OpenClaw checkout and expectation mode:

```bash
# Default expectation: legacy loader error should NOT appear
OPENCLAW_E2E_TARGET_REPO=/path/to/openclaw go test ./specs/whatsapp -v

# Baseline expectation mode: legacy loader error SHOULD appear
OPENCLAW_E2E_TARGET_REPO=/path/to/openclaw-upstream-main-repro \
OPENCLAW_E2E_EXPECT_LEGACY_LOADER_ERROR=1 \
go test ./specs/whatsapp -v

# Browser CDP loopback regression (native Go black-box flow)
OPENCLAW_E2E_TARGET_REPO=/path/to/openclaw \
OPENCLAW_E2E_ENABLE_BROWSER_CDP=1 \
go test ./specs/browser -v

# Weixin plugin CLI regression (native Go black-box flow)
OPENCLAW_E2E_TARGET_REPO=/path/to/openclaw \
OPENCLAW_E2E_ENABLE_WEIXIN=1 \
go test ./specs/weixin -v

# Media tool config auth regression (native Go gateway/tools.effective flow)
OPENCLAW_E2E_TARGET_REPO=/path/to/openclaw \
go test ./specs/mediaauth -v

# Custom provider config apiKey image auth smoke (proof test + optional Go CLI check)
OPENCLAW_E2E_TARGET_REPO=/path/to/openclaw \
node scripts/smoke/image-custom-provider-auth.mjs

# Optional baseline mode: explicitly expect browser-start CDP failure
OPENCLAW_E2E_TARGET_REPO=/path/to/openclaw/.worktrees/openclaw-main-e2e-cdp \
OPENCLAW_E2E_ENABLE_BROWSER_CDP=1 \
OPENCLAW_E2E_EXPECT_CDP_START_FAILURE=1 \
go test ./specs/browser -v

# Update service-env guard regression (Docker + systemd black-box)
OPENCLAW_E2E_TARGET_REPO=/path/to/openclaw \
go test ./specs/update -v

# Channel plugin trust: local-origin loader-gate follow-up
# (crabbox docker provider; pre-bakes a single openclaw image, reuses by tag)
OPENCLAW_E2E_TARGET_REPO=/path/to/openclaw \
go test ./specs/plugintrust -v

# Same spec, but assert the autoreview follow-up gap is closed
OPENCLAW_E2E_TARGET_REPO=/path/to/openclaw \
OPENCLAW_E2E_FOLLOWUP_EXPECT_FIXED=1 \
go test ./specs/plugintrust -v

# Device pairing requestId churn regression (native Go black-box flow)
OPENCLAW_E2E_TARGET_REPO=/path/to/openclaw \
OPENCLAW_E2E_ENABLE_DEVICES=1 \
go test ./specs/devices -v
```

Notes:

- Browser CDP spec is native Go orchestration and does not call the old shell regression script.
- Browser CDP spec is opt-in (`OPENCLAW_E2E_ENABLE_BROWSER_CDP=1`) because it launches real gateway/chrome processes and is slower than the default lane.
- Weixin CLI spec is also opt-in (`OPENCLAW_E2E_ENABLE_WEIXIN=1`) because it downloads and installs a plugin tarball, then runs interactive CLI probes through a pseudo-TTY.
- `specs/plugintrust` builds an openclaw image from a tar stream of `git ls-files` content (no writes to the host openclaw checkout). The first run takes 5–10 minutes; subsequent runs hit the local image cache (near-instant). Set `OPENCLAW_E2E_FORCE_REBUILD=1` to bypass the cache. Each openclaw checkout state gets a distinct tag (`openclaw-e2e-plugintrust:<HEAD-SHA>-<content-hash>`); stale images from older states accumulate but never collide. Remove them with `docker images | grep openclaw-e2e-plugintrust` + `docker rmi`.
- The openclaw checkout must have a clean `pnpm build` (including `build:plugin-sdk:dts`) before the image can build. If local `pnpm build` passes because of tsgo incremental cache, clear it first: `rm -rf dist/plugin-sdk/.tsbuildinfo && pnpm build:plugin-sdk:dts`. The docker build has no cache and will surface type errors that incremental builds hide.

## Notes

- This repository is intentionally separate from the Node test tree.
- Treat it as black-box only: no deep import into OpenClaw source internals.
- Relationship and boundary guidance: `docs/testing-relationship.md`.
