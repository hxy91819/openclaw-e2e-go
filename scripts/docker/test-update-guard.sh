#!/usr/bin/env bash
set -euo pipefail

# OpenClaw Update Service-Env Guard E2E Test
# Validates PR #75729: update should check live gateway state, not just inherited env markers
#
# Usage (inside container):
#   OPENCLAW_E2E_TARGET_REPO=/workspace/openclaw /workspace/openclaw-e2e-go/scripts/docker/test-update-guard.sh

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../../.." && pwd)"
TARGET_REPO="${OPENCLAW_E2E_TARGET_REPO:-/workspace/openclaw}"
OPENCLAW_HOME="${OPENCLAW_HOME:-$(mktemp -d)}"
export OPENCLAW_HOME

echo "=== OpenClaw Update Service-Env Guard E2E ==="
echo "Target repo: ${TARGET_REPO}"
echo "OPENCLAW_HOME: ${OPENCLAW_HOME}"

# Debug: check if target repo exists
if [ ! -d "${TARGET_REPO}" ]; then
    echo "FAIL: Target repo does not exist: ${TARGET_REPO}"
    exit 1
fi

if [ ! -f "${TARGET_REPO}/package.json" ]; then
    echo "FAIL: No package.json found in ${TARGET_REPO}"
    ls -la "${TARGET_REPO}" || true
    exit 1
fi

# ---------------------------------------------------------------------------
# Setup: build and install OpenClaw from source
# ---------------------------------------------------------------------------
cd "${TARGET_REPO}"

echo ""
echo "[1/6] Building OpenClaw..."
export CI=true
export PNPM_CONFIRM_MODULES_PURGE=false
pnpm install --frozen-lockfile
pnpm build

# Create a fake package install
# We need to avoid git detection, so we create a minimal structure without .git
INSTALL_DIR="${OPENCLAW_HOME}/install"
mkdir -p "${INSTALL_DIR}/node_modules/openclaw"

# Copy only necessary files to avoid disk space issues and git detection
# We need: package.json, dist/, node_modules/ (already installed), and some config files
cp "${TARGET_REPO}/package.json" "${INSTALL_DIR}/node_modules/openclaw/"
cp -r "${TARGET_REPO}/dist" "${INSTALL_DIR}/node_modules/openclaw/"
cp -r "${TARGET_REPO}/node_modules" "${INSTALL_DIR}/node_modules/openclaw/" 2>/dev/null || true
# Copy any other necessary files...
for file in "${TARGET_REPO}"/*.json "${TARGET_REPO}"/*.md "${TARGET_REPO}"/*.yaml "${TARGET_REPO}"/*.yml; do
    [ -f "$file" ] && cp "$file" "${INSTALL_DIR}/node_modules/openclaw/" 2>/dev/null || true
done

# Create wrapper script
mkdir -p "${INSTALL_DIR}/bin"
cat > "${INSTALL_DIR}/bin/openclaw" << 'EOF'
#!/usr/bin/env bash
NODE_PATH="${OPENCLAW_HOME}/install/node_modules" exec node "${OPENCLAW_HOME}/install/node_modules/openclaw/dist/index.js" "$@"
EOF
chmod +x "${INSTALL_DIR}/bin/openclaw"
export PATH="${INSTALL_DIR}/bin:${PATH}"

# Verify
openclaw --version

# ---------------------------------------------------------------------------
# Helper: run command with inherited gateway service env (simulating agent exec)
# ---------------------------------------------------------------------------
run_with_gateway_env() {
    local cmd="$1"
    # Simulate agent exec: same env as gateway service, but not necessarily child process
    OPENCLAW_HOME="${OPENCLAW_HOME}" \
    OPENCLAW_SERVICE_MARKER=openclaw \
    OPENCLAW_SERVICE_KIND=gateway \
    PATH="${PATH}" \
    bash -c "${cmd}"
}

# ---------------------------------------------------------------------------
# Helper: start/stop gateway process directly (no systemd)
# ---------------------------------------------------------------------------
GATEWAY_PID_FILE="${OPENCLAW_HOME}/gateway.pid"

start_gateway() {
    OPENCLAW_HOME="${OPENCLAW_HOME}" \
    OPENCLAW_SERVICE_MARKER=openclaw \
    OPENCLAW_SERVICE_KIND=gateway \
    PATH="${PATH}" \
    openclaw gateway run --allow-unconfigured > "${OPENCLAW_HOME}/gateway.log" 2>&1 &
    echo $! > "${GATEWAY_PID_FILE}"
    sleep 3

    if ! kill -0 "$(cat ${GATEWAY_PID_FILE})" 2>/dev/null; then
        echo "FAIL: Gateway process failed to start"
        cat "${OPENCLAW_HOME}/gateway.log" || true
        exit 1
    fi
    echo "Gateway is running (PID: $(cat ${GATEWAY_PID_FILE}))"
}

stop_gateway() {
    if [ -f "${GATEWAY_PID_FILE}" ]; then
        local pid=$(cat "${GATEWAY_PID_FILE}")
        if kill -0 "$pid" 2>/dev/null; then
            kill "$pid" 2>/dev/null || true
            sleep 2
        fi
        rm -f "${GATEWAY_PID_FILE}"
    fi
    echo "Gateway is stopped"
}

# ---------------------------------------------------------------------------
# Test 1: Gateway running + --no-restart → update should refuse
# ---------------------------------------------------------------------------
echo ""
echo "[2/5] Test 1: Gateway RUNNING + --no-restart → update should REFUSE"

start_gateway

# Attempt update with --no-restart from inside gateway env context
# This should be refused because gateway is still running and updater won't stop it
set +e
UPDATE_OUTPUT=$(run_with_gateway_env "openclaw update --yes --no-restart 2>&1")
UPDATE_EXIT=$?
set -e

echo "Update output: ${UPDATE_OUTPUT}"

if echo "${UPDATE_OUTPUT}" | grep -q "Package updates cannot run from inside the gateway service process"; then
    echo "PASS: Update correctly refused when gateway is running and --no-restart"
else
    echo "FAIL: Update should have been refused but was not (exit: ${UPDATE_EXIT})"
    exit 1
fi

stop_gateway

# ---------------------------------------------------------------------------
# Test 2: Gateway running + default restart (no systemd) → conservative refusal
# ---------------------------------------------------------------------------
echo ""
echo "[3/5] Test 2: Gateway RUNNING + default restart (no systemd) → conservative refusal"

start_gateway

# Without systemd, the updater cannot inspect service state, so it conservatively refuses
set +e
UPDATE_OUTPUT=$(run_with_gateway_env "openclaw update --yes 2>&1")
UPDATE_EXIT=$?
set -e

echo "Update output: ${UPDATE_OUTPUT}"
echo "Update exit code: ${UPDATE_EXIT}"

# Check for refusal message
if echo "${UPDATE_OUTPUT}" | grep -q "Package updates cannot run from inside the gateway service process"; then
    echo "PASS: Update correctly refused (conservative when service state cannot be inspected)"
else
    echo "FAIL: Update should have been refused when service state cannot be inspected"
    stop_gateway
    exit 1
fi

stop_gateway

# ---------------------------------------------------------------------------
# Test 3: Gateway stopped + inherited marker (no systemd) → conservative refusal
# ---------------------------------------------------------------------------
echo ""
echo "[4/5] Test 3: Gateway STOPPED + inherited env marker (no systemd) → conservative refusal"

stop_gateway
sleep 2

# Without systemd, the updater cannot confirm the service is stopped, so it conservatively refuses
set +e
UPDATE_OUTPUT=$(run_with_gateway_env "openclaw update --yes --no-restart 2>&1")
UPDATE_EXIT=$?
set -e

echo "Update output: ${UPDATE_OUTPUT}"
echo "Update exit code: ${UPDATE_EXIT}"

if echo "${UPDATE_OUTPUT}" | grep -q "Package updates cannot run from inside the gateway service process"; then
    echo "PASS: Update correctly refused (conservative when service state cannot be confirmed)"
else
    echo "FAIL: Update should have been refused when service state cannot be confirmed"
    exit 1
fi

# ---------------------------------------------------------------------------
# Test 4: Verify post-core update process does not inherit service markers
# ---------------------------------------------------------------------------
echo ""
echo "[5/5] Test 4: Post-core update process should not inherit service markers"

# This is harder to verify in e2e without actually installing a new version.
# We verify indirectly: if the update command reaches npm install, the child
# spawn env should be clean. We'll check via a mock in a unit test instead.
echo "SKIP: Verified in unit test 'does not carry gateway service markers into the post-core update process'"

# ---------------------------------------------------------------------------
# Cleanup
# ---------------------------------------------------------------------------
echo ""
echo "=== All E2E tests passed ==="
stop_gateway
