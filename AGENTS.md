# AGENTS.md — openclaw-e2e-go

## Purpose

External black-box E2E test lane for OpenClaw CLI flows. This repo is intentionally separate from the Node test tree.

## Testing Layers

```
Layer 1: Main repo unit/integration (fast, deterministic)
   ↓
Layer 2: Main repo e2e/smoke (in-repo gateway behavior)
   ↓
Layer 3: openclaw-e2e-go (black-box command-path validation)
   ├─ Layer 3a: Native Go specs (direct command spawn)
   └─ Layer 3b: Container-isolated specs (clean env, OS-level)
       ├─ Default: crabbox `--provider docker` (see "Layer 3b transport")
       └─ Exception: raw `docker run` (only when crabbox cannot satisfy the need)
```

**Rule of thumb:**
- Fast logic assertions → Main repo
- CLI behavior that can be tested with `runner.RunCommand` → Layer 3a
- Anything that needs a clean container, OS-level isolation, or simulated process trees → **Layer 3b**

## Layer 3b transport: crabbox first, raw docker only on hard exceptions

Default container-isolated specs MUST use `crabbox run --provider docker`. The
goal is one transport, predictable lease lifecycle, and free reuse of crabbox
artifact/observability features.

| Need | crabbox docker provider | Raw docker | Verdict |
|------|------------------------|-----------|---------|
| Clean ubuntu container, run a bash script, capture stdout | ✅ | ✅ | **Use crabbox** |
| Multiple env vars, fixtures synced from cwd | ✅ (`--allow-env`, sync) | ✅ | **Use crabbox** |
| systemd PID 1 / `--privileged` / `--cgroupns=host` | ❌ not exposed | ✅ | **Raw docker, document why** |
| Host bind-mount of a sibling repo (avoid syncing GBs) | ❌ no `-v` flag | ✅ | **Raw docker, document why** |
| Long-lived warm container reused across runs | ✅ (`crabbox warmup --id`) | manual | **Use crabbox** |

When picking raw docker, the spec MUST include a top-of-file comment that:
1. States exactly which capability crabbox does not currently provide.
2. Cites the relevant crabbox source file.
3. Notes the migration trigger (e.g. "revisit when crabbox supports
   `--docker-privileged`").

Currently the only raw-docker spec is `specs/update`; see its comment block.

## When to Use Container-Isolated Tests

| Scenario | Container? | Transport | Reason |
|----------|------------|-----------|--------|
| Gateway service lifecycle (start/stop/restart, real systemd) | **Yes** | Raw docker | Needs `--privileged` + cgroup mount; crabbox docker provider does not expose these flags |
| Env marker inheritance across process boundaries | **Yes** | crabbox | Clean OS-level env isolation in a fresh container is enough |
| Package update from inside gateway process tree | **Yes** | Raw docker | Needs systemd to query real service state |
| Plugin loader / catalog / setup behavior under different plugin origins | **Yes** | crabbox | Single-process CLI invocations + marker files; no systemd |
| Simple CLI output assertions | No | Layer 3a | Use native Go `runner.RunCommand` |
| Channel/plugin resolution against bundled-only set | No | Layer 3a | No isolation needed |

## Quick Start

```bash
cd /path/to/openclaw-e2e-go
go test ./...

# Run specific spec categories
go test ./specs/whatsapp -v                    # Simple CLI regression
OPENCLAW_E2E_ENABLE_BROWSER_CDP=1 go test ./specs/browser -v  # Browser (slow, opt-in)
OPENCLAW_E2E_TARGET_REPO=/path/to/openclaw go test ./specs/update -v  # Docker-based
```

## Docker-Based Test Pattern

### File Layout

```
specs/<feature>/
├── <feature>_test.go              # Go spec: builds image, runs container, asserts
scripts/docker/
├── Dockerfile                     # Base image (Ubuntu + Node.js + pnpm + systemd)
└── test-<feature>.sh              # Bash script executed inside container
```

### Writing a New Docker-Based Spec

**Step 1: Create the Dockerfile (if needed)**

Reuse the existing base image unless you need special dependencies:

```dockerfile
# scripts/docker/Dockerfile
FROM ubuntu:22.04

ENV DEBIAN_FRONTEND=noninteractive

# Install systemd, Node.js 22, pnpm, and any test-specific deps
RUN apt-get update && apt-get install -y \
    systemd curl ca-certificates git build-essential \
    && rm -rf /var/lib/apt/lists/*

# Install Node.js 22
RUN curl -fsSL https://deb.nodesource.com/setup_22.x | bash - \
    && apt-get install -y nodejs \
    && rm -rf /var/lib/apt/lists/*

# Enable pnpm
RUN corepack enable && corepack prepare pnpm@latest --activate
ENV PNPM_HOME=/opt/pnpm
ENV PATH=$PNPM_HOME:$PATH
RUN mkdir -p $PNPM_HOME

WORKDIR /workspace
CMD ["/lib/systemd/systemd"]
```

**Step 2: Create the Bash test script**

```bash
#!/usr/bin/env bash
set -euo pipefail

# 1. Setup: build OpenClaw from mounted source
cd "${OPENCLAW_E2E_TARGET_REPO:-/workspace/openclaw}"
export CI=true
pnpm install --frozen-lockfile
pnpm build

# 2. Create fake install (non-git to force package mode)
INSTALL_DIR="${OPENCLAW_HOME:-$(mktemp -d)}/install"
mkdir -p "${INSTALL_DIR}/node_modules/openclaw"
cp package.json "${INSTALL_DIR}/node_modules/openclaw/"
cp -r dist "${INSTALL_DIR}/node_modules/openclaw/"

# 3. Create wrapper
mkdir -p "${INSTALL_DIR}/bin"
cat > "${INSTALL_DIR}/bin/openclaw" << 'EOF'
#!/usr/bin/env bash
exec node "${OPENCLAW_HOME}/install/node_modules/openclaw/dist/index.js" "$@"
EOF
chmod +x "${INSTALL_DIR}/bin/openclaw"
export PATH="${INSTALL_DIR}/bin:${PATH}"

# 4. Define test scenarios
run_with_env() {
    OPENCLAW_SERVICE_MARKER=openclaw \
    OPENCLAW_SERVICE_KIND=gateway \
    bash -c "$1"
}

# 5. Test cases
echo "[TEST 1] Scenario A → should PASS"
# ... test logic ...
echo "PASS: ..."

echo "[TEST 2] Scenario B → should REFUSE"
# ... test logic ...
echo "PASS: ..."

echo "=== All tests passed ==="
```

**Step 3: Create the Go spec**

```go
package yourfeature_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"openclaw-e2e-go/internal/runner"
	. "github.com/onsi/gomega"
)

func TestYourFeature(t *testing.T) {
	g := NewWithT(t)

	// Find repo root
	repoRoot, err := filepath.Abs(".")
	g.Expect(err).NotTo(HaveOccurred())

	targetRepo := os.Getenv("OPENCLAW_E2E_TARGET_REPO")
	if targetRepo == "" {
		// Default: sibling "openclaw" or ../../openclaw-lane/lane2
		targetRepo = filepath.Join(repoRoot, "..", "openclaw")
		if _, err := os.Stat(targetRepo); os.IsNotExist(err) {
			targetRepo = filepath.Join(repoRoot, "..", "..", "openclaw-lane", "lane2")
		}
	}
	targetRepo, err = filepath.Abs(targetRepo)
	g.Expect(err).NotTo(HaveOccurred())

	imageName := "openclaw-e2e-systemd-node"

	// Build image if needed
	buildRes := runner.RunCommand(
		repoRoot, 5*time.Minute,
		"docker", "build", "-t", imageName,
		"-f", filepath.Join(repoRoot, "scripts", "docker", "Dockerfile"),
		".",
	)
	g.Expect(buildRes.ExitCode).To(Equal(0))

	// Run container
	containerName := fmt.Sprintf("openclaw-e2e-%s-%d", "yourfeature", time.Now().Unix())
	res := runner.RunCommand(
		repoRoot, 10*time.Minute,
		"docker", "run", "--rm",
		"--name", containerName,
		"-v", fmt.Sprintf("%s:/workspace/openclaw", targetRepo),
		"-v", fmt.Sprintf("%s:/workspace/openclaw-e2e-go", repoRoot),
		"-e", "OPENCLAW_E2E_TARGET_REPO=/workspace/openclaw",
		"-e", "CI=true",
		imageName,
		"bash", "-lc", "/workspace/openclaw-e2e-go/scripts/docker/test-yourfeature.sh",
	)

	combined := res.Stdout + "\n" + res.Stderr

	// Assert
	g.Expect(combined).To(ContainSubstring("PASS: ..."))
	g.Expect(combined).To(ContainSubstring("All tests passed"))
	g.Expect(strings.ToUpper(combined)).NotTo(ContainSubstring("FAIL:"))
}
```

**Step 4: Update README.md**

Add the new spec to the quick start section:

```markdown
# Your feature regression (Docker-based)
OPENCLAW_E2E_TARGET_REPO=/path/to/openclaw \
go test ./specs/yourfeature -v
```

## Design Principles

1. **Black-box only**: No deep import into OpenClaw source. Spawn commands and assert output.
2. **Isolated env**: Each test gets its own `OPENCLAW_HOME` temp dir.
3. **Deterministic**: Pin Node.js/pnpm versions in Dockerfile. Use `--frozen-lockfile`.
4. **Fast failure**: Use `set -euo pipefail` in bash scripts. Fail loudly.
5. **Conservative assertions**: Assert what MUST be true, not what happens to be true.

## Existing Specs Reference

| Spec | Type | Opt-in | Duration | Needs |
|------|------|--------|----------|-------|
| `specs/mediaauth` | Native Go | No | ~seconds-minutes | None |
| `scripts/smoke/image-custom-provider-auth.mjs` | Smoke wrapper | No | ~minutes | Main-repo proof test |
| `specs/browser` | Native Go | Yes (`ENABLE_BROWSER_CDP`) | ~minutes | Chrome, real gateway |
| `specs/weixin` | Native Go | Yes (`ENABLE_WEIXIN`) | ~minutes | Plugin tarball, pseudo-TTY |
| `specs/update` | Raw docker (systemd) | No | ~minutes | Privileged container, cgroup mount |
| `specs/plugintrust` | crabbox docker provider (pre-baked image) | No | first run ~minutes, cached ~seconds | Docker + crabbox; no privileged needed |

## Troubleshooting

**"No match for platform" when building image:**
The base image may not support your architecture. Switch to `ubuntu:22.04` and install systemd manually.

**"System has not been booted with systemd":**
Use `--privileged -v /sys/fs/cgroup:/sys/fs/cgroup:ro` and set entrypoint to `/lib/systemd/systemd`, or skip systemd and manage processes directly in bash.

**"cp: no space left on device":**
Copy only necessary files (package.json, dist/, node_modules). Avoid `cp -r` of the entire repo which includes `.git`, `.worktrees`, etc.

**Gateway fails to start with "Missing config":**
Pass `--allow-unconfigured` or create a minimal config file in `OPENCLAW_HOME`.

## Maintenance

- Update Dockerfile when OpenClaw bumps Node.js requirements.
- Rebuild base image periodically: `docker build -t openclaw-e2e-systemd-node -f scripts/docker/Dockerfile .`
- Keep bash scripts idempotent where possible (safe to re-run).

## Pre-baked image specs (plugintrust pattern)

Specs that use the pre-baked docker image pattern (currently `specs/plugintrust`) have these constraints:

1. **Image build requires a clean `pnpm build`**. The Dockerfile runs `pnpm install && pnpm build` in a fresh container with no tsgo incremental cache. If local `pnpm build` passes only because of `(cached)` annotations, the docker build will fail. Verify with: `rm -rf dist/plugin-sdk/.tsbuildinfo && pnpm build:plugin-sdk:dts`.

2. **Image tag is content-hashed**. Format: `openclaw-e2e-plugintrust:<HEAD-SHA>-<file-size-fingerprint>`. Same checkout state → same tag → cache hit. Different state → new build. Stale images accumulate; remove with `docker images | grep openclaw-e2e-plugintrust`.

3. **`OPENCLAW_E2E_FORCE_REBUILD=1`** bypasses the cache and forces a full docker build. Use after touching openclaw source files that don't change file sizes (edits within same byte count won't change the fingerprint; force rebuild or commit to get a new hash).

4. **Pitfall: `--workspace-concurrency`**. pnpm 11 removed this flag. The Dockerfile must not pass it to `pnpm install`. `COPY patches patches` is also required because pnpm-workspace.yaml references patched dependencies.

5. **Fixture marker protocol**. Plugin fixtures use env-var-driven marker files (`PLUGINTRUST_SETUP_IMPORT_MARKER`, `PLUGINTRUST_SETUP_REGISTER_MARKER`) instead of grepping CLI text. The bash probe runs under `set -u` (not `set -e`); failures accumulate in a `FAIL_LOG` and the script exits non-zero only at the end. This lets all four cases run to completion regardless of earlier failures.
