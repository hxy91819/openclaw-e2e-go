# Memory Provider Smoke Tests

Manual verification scripts for OpenClaw memory embedding provider behavior.
Run these when reviewing PR changes to the local embedding lifecycle, or when
upgrading `node-llama-cpp`.

## Scripts

### `memory-provider-close.mjs`

Verifies the local embedding provider’s close lifecycle. Loads a real embedding
model, measures RSS, closes the provider, and asserts native memory is released.

```
from openclaw-e2e-go root:

  # test PR code (default mode)
  node scripts/smoke/memory-provider-close.mjs

  # test main (baseline / old code)
  node scripts/smoke/memory-provider-close.mjs --mode main

  # target a specific checkout
  OPENCLAW_SMOKE_REPO=/path/to/openclaw node scripts/smoke/memory-provider-close.mjs
```

**Prerequisite:** `node-llama-cpp` must be installed in the target checkout:

```bash
cd ../openclaw
pnpm add -w node-llama-cpp --save-optional
```

### `image-custom-provider-auth.mjs`

Validates the #85570 fix: custom provider credentials in
`models.providers.*.apiKey` must be honored for image-tool auto-discovery.

This smoke intentionally runs the main-repo proof test because the user bug
lives in deferred `image` tool execute preflight, not in a standalone CLI
surface that `tools.effective` alone can prove.

```
from openclaw-e2e-go root:

  OPENCLAW_E2E_TARGET_REPO=/path/to/openclaw \
  node scripts/smoke/image-custom-provider-auth.mjs

  # optional black-box CLI companion
  OPENCLAW_E2E_TARGET_REPO=/path/to/openclaw \
  go test ./specs/mediaauth -run TestCustomProviderConfigApiKeyImageDescribeCLI -v
```

**Prerequisite:** target checkout must contain
`src/agents/tools/image-tool.custom-provider-auth.proof.test.ts`.

## When to use

| Scenario                     | Use?   |
|------------------------------|--------|
| Review memory provider PR    | Yes    |
| Review image custom-provider auth fix (#85570) | Yes |
| node-llama-cpp upgrade       | Yes    |
| Release path (CI)            | No — manual only |

These scripts are intentionally manual. They require a native dependency and
are used for ad-hoc verification, not automated regression.
