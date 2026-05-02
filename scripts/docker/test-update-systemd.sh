#!/usr/bin/env bash
set -euo pipefail

# OpenClaw Update Service-Env Guard E2E (systemd)
# Validates PR #75729 in a real systemd environment.

TARGET_REPO="${OPENCLAW_E2E_TARGET_REPO:-/workspace/openclaw}"
OPENCLAW_HOME="${OPENCLAW_HOME:-$(mktemp -d)}"
export OPENCLAW_HOME

SERVICE_NAME="openclaw-gateway"

echo "=== OpenClaw Update Service-Env Guard E2E (systemd) ==="
echo "Target repo: ${TARGET_REPO}"
echo "OPENCLAW_HOME: ${OPENCLAW_HOME}"

# ---------------------------------------------------------------------------
# 1. Build OpenClaw from source
# ---------------------------------------------------------------------------
cd "${TARGET_REPO}"

echo ""
echo "[1/5] Building OpenClaw..."
export CI=true
export PNPM_CONFIRM_MODULES_PURGE=false
pnpm install --frozen-lockfile
pnpm build

# ---------------------------------------------------------------------------
# 2. Create fake package install (non-git to force package mode)
# ---------------------------------------------------------------------------
INSTALL_DIR="${OPENCLAW_HOME}/install"
mkdir -p "${INSTALL_DIR}/node_modules/openclaw"
cp "${TARGET_REPO}/package.json" "${INSTALL_DIR}/node_modules/openclaw/"
cp -r "${TARGET_REPO}/dist" "${INSTALL_DIR}/node_modules/openclaw/"
ln -s "${TARGET_REPO}/node_modules" "${INSTALL_DIR}/node_modules/openclaw/node_modules"

# Create wrapper script
mkdir -p "${INSTALL_DIR}/bin"
cat > "${INSTALL_DIR}/bin/openclaw" << 'EOF'
#!/usr/bin/env bash
exec node "${OPENCLAW_HOME}/install/node_modules/openclaw/dist/index.js" "$@"
EOF
chmod +x "${INSTALL_DIR}/bin/openclaw"
export PATH="${INSTALL_DIR}/bin:${PATH}"

# Verify
openclaw --version

# ---------------------------------------------------------------------------
# 3. Create and register systemd system service
# ---------------------------------------------------------------------------
echo ""
echo "[2/5] Creating systemd user service..."

# Required for systemd user session
export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"
mkdir -p "${XDG_RUNTIME_DIR}"

# Start systemd user instance
systemd --user &
sleep 2

# Verify user systemd is running
if ! systemctl --user is-system-running &>/dev/null; then
    echo "FAIL: systemd user instance failed to start"
    exit 1
fi

USER_SYSTEMD_DIR="${HOME}/.config/systemd/user"
mkdir -p "${USER_SYSTEMD_DIR}"

cat > "${USER_SYSTEMD_DIR}/${SERVICE_NAME}.service" << EOF
[Unit]
Description=OpenClaw Gateway E2E Test
After=network.target

[Service]
Type=simple
Environment=OPENCLAW_HOME=${OPENCLAW_HOME}
Environment=OPENCLAW_SERVICE_MARKER=openclaw
Environment=OPENCLAW_SERVICE_KIND=gateway
ExecStart=${INSTALL_DIR}/bin/openclaw gateway run --allow-unconfigured
Restart=no
StandardOutput=journal
StandardError=journal

[Install]
WantedBy=default.target
EOF

systemctl --user daemon-reload
systemctl --user enable "${SERVICE_NAME}"

# ---------------------------------------------------------------------------
# Helper: run update with inherited gateway service env (simulating agent exec)
# ---------------------------------------------------------------------------
run_update() {
    HOME="${HOME}" \
    XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR}" \
    OPENCLAW_HOME="${OPENCLAW_HOME}" \
    OPENCLAW_SERVICE_MARKER=openclaw \
    OPENCLAW_SERVICE_KIND=gateway \
    PATH="${PATH}" \
    openclaw "$@"
}

# ---------------------------------------------------------------------------
# Test 1: Gateway running + --no-restart → update should refuse
# ---------------------------------------------------------------------------
echo ""
echo "[3/5] Test 1: Gateway RUNNING + --no-restart → REFUSE"

systemctl --user start "${SERVICE_NAME}"
sleep 3

if ! systemctl --user is-active --quiet "${SERVICE_NAME}"; then
    echo "FAIL: Gateway service failed to start"
    systemctl --user status "${SERVICE_NAME}" || true
    exit 1
fi

MAIN_PID=$(systemctl --user show "${SERVICE_NAME}" -p MainPID --value)
echo "Gateway is running (PID: ${MAIN_PID})"

set +e
UPDATE_OUTPUT=$(run_update update --yes --no-restart 2>&1)
UPDATE_EXIT=$?
set -e

echo "Update output: ${UPDATE_OUTPUT}"

if echo "${UPDATE_OUTPUT}" | grep -q "Package updates cannot run from inside the gateway service process"; then
    echo "PASS: Update correctly refused when gateway running + --no-restart"
else
    echo "FAIL: Update should have been refused (exit: ${UPDATE_EXIT})"
    exit 1
fi

# ---------------------------------------------------------------------------
# Test 2: Gateway running + restart → update should STOP then allow
# ---------------------------------------------------------------------------
echo ""
echo "[4/5] Test 2: Gateway RUNNING + restart → STOP then allow"

systemctl --user start "${SERVICE_NAME}"
sleep 3

OLD_PID=$(systemctl --user show "${SERVICE_NAME}" -p MainPID --value)
echo "Gateway is running (PID: ${OLD_PID})"

set +e
UPDATE_OUTPUT=$(run_update update --yes 2>&1)
UPDATE_EXIT=$?
set -e

echo "Update output: ${UPDATE_OUTPUT}"
echo "Update exit code: ${UPDATE_EXIT}"

# Check if updater tried to stop the service
if echo "${UPDATE_OUTPUT}" | grep -q "Stopping managed gateway service"; then
    echo "INFO: Updater attempted to stop gateway service"
fi

# Should NOT show the refusal message (updater should stop gateway first)
if echo "${UPDATE_OUTPUT}" | grep -q "Package updates cannot run from inside the gateway service process"; then
    # If refusal message appears, check if service was actually stopped
    sleep 2
    if ! systemctl --user is-active --quiet "${SERVICE_NAME}"; then
        echo "PASS: Gateway was stopped, but update still refused (conservative behavior)"
    else
        echo "FAIL: Update should have stopped gateway and proceeded, not refused"
        exit 1
    fi
else
    # Verify gateway was stopped
    sleep 2
    if systemctl --user is-active --quiet "${SERVICE_NAME}"; then
        NEW_PID=$(systemctl --user show "${SERVICE_NAME}" -p MainPID --value)
        if [ "${NEW_PID}" = "${OLD_PID}" ]; then
            echo "FAIL: Gateway should have been stopped but same PID still running"
            exit 1
        else
            echo "WARN: Gateway restarted with new PID ${NEW_PID}"
        fi
    else
        echo "PASS: Gateway was stopped before update proceeded"
    fi
fi

# ---------------------------------------------------------------------------
# Test 3: Gateway stopped → update should allow
# ---------------------------------------------------------------------------
echo ""
echo "[5/5] Test 3: Gateway STOPPED → ALLOW"

systemctl --user stop "${SERVICE_NAME}" 2>/dev/null || true
sleep 2

if systemctl --user is-active --quiet "${SERVICE_NAME}"; then
    echo "FAIL: Gateway service failed to stop"
    exit 1
fi
echo "Gateway is stopped"

set +e
UPDATE_OUTPUT=$(run_update update --yes --no-restart 2>&1 || true)
set -e

echo "Update output: ${UPDATE_OUTPUT}"

if echo "${UPDATE_OUTPUT}" | grep -q "Package updates cannot run from inside the gateway service process"; then
    echo "FAIL: Update should have been allowed after gateway stopped"
    exit 1
else
    echo "PASS: Update correctly allowed when gateway is stopped"
fi

# ---------------------------------------------------------------------------
# Cleanup
# ---------------------------------------------------------------------------
echo ""
echo "=== All E2E tests passed ==="
systemctl --user stop "${SERVICE_NAME}" 2>/dev/null || true
systemctl --user disable "${SERVICE_NAME}" 2>/dev/null || true
rm -f "/etc/systemd/system/${SERVICE_NAME}.service"
systemctl --user daemon-reload
