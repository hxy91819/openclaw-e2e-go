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

# Optional baseline mode: explicitly expect browser-start CDP failure
OPENCLAW_E2E_TARGET_REPO=/path/to/openclaw/.worktrees/openclaw-main-e2e-cdp \
OPENCLAW_E2E_ENABLE_BROWSER_CDP=1 \
OPENCLAW_E2E_EXPECT_CDP_START_FAILURE=1 \
go test ./specs/browser -v

# Update service-env guard regression (Docker + systemd black-box)
OPENCLAW_E2E_TARGET_REPO=/path/to/openclaw \
go test ./specs/update -v
```

Notes:

- Browser CDP spec is native Go orchestration and does not call the old shell regression script.
- Browser CDP spec is opt-in (`OPENCLAW_E2E_ENABLE_BROWSER_CDP=1`) because it launches real gateway/chrome processes and is slower than the default lane.
- Weixin CLI spec is also opt-in (`OPENCLAW_E2E_ENABLE_WEIXIN=1`) because it downloads and installs a plugin tarball, then runs interactive CLI probes through a pseudo-TTY.

## Notes

- This repository is intentionally separate from the Node test tree.
- Treat it as black-box only: no deep import into OpenClaw source internals.
- Relationship and boundary guidance: `docs/testing-relationship.md`.
