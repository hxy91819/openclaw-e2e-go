#!/usr/bin/env bash
# OpenClaw e2e (plugintrust): black-box probe for local-origin trust gating.
#
# Validates the direction recorded in
#   openclaw/my_docs/my_docs/04-cases/2026-04-10-channel-workspace-shadow-case/
#       pr-86953-autoreview-follow-up.zh.md
#
# What we actually probe
# ----------------------
# The PR ships a setup-only loader gate that today only refuses to import
# `origin === "workspace"` plugins when they are not explicitly trusted.
# We exercise the gate through `channels add` (CLI) which loads the
# plugin's *setup-entry* (declared via package.json `openclaw.setupEntry`),
# NOT its full `extensions` entry. The setup-entry is what black-box CLI
# probes can observe; the full entry only gets imported by the gateway
# long-lived process and is out of scope for this spec.
#
# How we observe loader behavior in a black box
# ---------------------------------------------
# Each fixture writes markers via fs.writeFileSync. The interesting ones
# for `channels add` are the setup-entry markers:
#   PLUGINTRUST_SETUP_IMPORT_MARKER   -- setup-entry top-level (proves require()).
#   PLUGINTRUST_SETUP_REGISTER_MARKER -- inside setup.validateInput (proves
#                                        OpenClaw drove the setup hook).
#
# The full-entry markers (PLUGINTRUST_IMPORT_MARKER / _REGISTER_MARKER)
# stay defined so that, if a future case wants to probe the gateway path,
# it can flip to those. For `channels add` they are expected to be
# absent in EVERY case (the CLI does not import the full entry).
#
# Failure handling
# ----------------
# `set -u + set -o pipefail` are on, but `set -e` is OFF: every case runs
# to completion regardless of earlier failures. Each case records its
# verdict into a global FAILURES counter; the script exits non-zero only
# at the end if any case failed.

set -uo pipefail

# ---------------------------------------------------------------------------
# Discovery
# ---------------------------------------------------------------------------
SYNC_ROOT="${CRABBOX_REMOTE_WORK_DIR:-/workspace/crabbox}"
FIXTURES="${SYNC_ROOT}/scripts/fixtures/plugintrust"
OPENCLAW_BIN="$(command -v openclaw)"
EXPECT_FIXED="${OPENCLAW_E2E_FOLLOWUP_EXPECT_FIXED:-0}"

echo "=== plugintrust local-origin follow-up e2e ==="
echo "openclaw bin   : ${OPENCLAW_BIN}"
echo "openclaw build : $(${OPENCLAW_BIN} --version 2>&1 || true)"
echo "fixtures       : ${FIXTURES}"
echo "expect-fixed   : ${EXPECT_FIXED}"
echo

if [ ! -d "${FIXTURES}/workspace-shadow" ] || [ ! -d "${FIXTURES}/load-paths-shadow" ]; then
    echo "FAIL: fixtures missing under ${FIXTURES}"
    ls -la "${SYNC_ROOT}" || true
    exit 1
fi

# ---------------------------------------------------------------------------
# Global failure tracker (exported through subshells via tmpfile)
# ---------------------------------------------------------------------------
FAIL_LOG="$(mktemp /tmp/plugintrust-fails-XXXXXX)"
: > "${FAIL_LOG}"

record_fail() {
    local case_id="$1"
    local message="$2"
    echo "FAIL: ${case_id}: ${message}"
    echo "${case_id}: ${message}" >> "${FAIL_LOG}"
}

# ---------------------------------------------------------------------------
# Per-case scaffolding
# ---------------------------------------------------------------------------
new_case_env() {
    local case_id="$1"
    local home_dir
    home_dir="$(mktemp -d "/tmp/oc-home-${case_id}-XXXXXX")"
    local marker_dir
    marker_dir="$(mktemp -d "/tmp/oc-markers-${case_id}-XXXXXX")"
    echo "${home_dir}:${marker_dir}"
}

place_workspace_fixture() {
    local home_dir="$1"
    local fixture_src="$2"
    local plugin_id="$3"
    local target="${home_dir}/.openclaw/workspace/.openclaw/extensions/${plugin_id}"
    mkdir -p "$(dirname "${target}")"
    cp -r "${fixture_src}" "${target}"
}

place_load_paths_fixture() {
    local fixture_src="$1"
    local target="$2"
    rm -rf "${target}"
    mkdir -p "$(dirname "${target}")"
    cp -r "${fixture_src}" "${target}"
}

write_config() {
    local home_dir="$1"
    local body="$2"
    mkdir -p "${home_dir}/.openclaw"
    printf '%s\n' "${body}" > "${home_dir}/.openclaw/openclaw.json"
}

# Run an openclaw command with all four marker env vars wired in. We do
# not export OPENCLAW_SERVICE_MARKER -- this is a CLI setup path, not a
# gateway path. We never `set -e`; we capture rc only for the log.
run_probe() {
    local home_dir="$1"
    local marker_dir="$2"
    local canary="$3"
    shift 3
    OPENCLAW_HOME="${home_dir}" \
    PLUGINTRUST_IMPORT_MARKER="${marker_dir}/import.marker" \
    PLUGINTRUST_REGISTER_MARKER="${marker_dir}/register.marker" \
    PLUGINTRUST_SETUP_IMPORT_MARKER="${marker_dir}/setup-import.marker" \
    PLUGINTRUST_SETUP_REGISTER_MARKER="${marker_dir}/setup-register.marker" \
    PLUGINTRUST_CANARY="${canary}" \
    timeout 60s "${OPENCLAW_BIN}" "$@" \
        > "${marker_dir}/cmd.stdout" 2> "${marker_dir}/cmd.stderr"
    local rc=$?
    echo "  cmd exit=${rc}; logs in ${marker_dir}/"
    return 0
}

assert_no_marker() {
    local marker_dir="$1"
    local kind="$2"
    local case_id="$3"
    local marker="${marker_dir}/${kind}.marker"
    if [ -e "${marker}" ]; then
        record_fail "${case_id}" "${kind} marker present, plugin code executed; payload: $(cat "${marker}" | tr '\n' ' ')"
        return 1
    fi
    echo "  ok: ${kind} marker absent"
    return 0
}

assert_marker() {
    local marker_dir="$1"
    local kind="$2"
    local case_id="$3"
    local expected_canary="$4"
    local marker="${marker_dir}/${kind}.marker"
    if [ ! -e "${marker}" ]; then
        record_fail "${case_id}" "${kind} marker missing, plugin did NOT execute (cmd.stderr tail: $(tail -n 5 "${marker_dir}/cmd.stderr" 2>/dev/null | tr '\n' '|'))"
        return 1
    fi
    if ! grep -qF "canary=${expected_canary}" "${marker}"; then
        record_fail "${case_id}" "${kind} marker does not carry canary ${expected_canary}; payload: $(cat "${marker}" | tr '\n' ' ')"
        return 1
    fi
    echo "  ok: ${kind} marker present with expected canary"
    return 0
}

# ---------------------------------------------------------------------------
# CASE 1 -- Untrusted workspace shadow MUST NOT execute.
#           Setup-entry import/register markers must both be absent.
#           Full-entry markers must also be absent (no path imports them).
# ---------------------------------------------------------------------------
echo "[CASE 1] workspace-origin shadow + no allow / no entries -> setup-entry MUST NOT load"
case1_failures_before="$(wc -l < "${FAIL_LOG}")"
IFS=: read -r HOME1 MARK1 < <(new_case_env "case1")
place_workspace_fixture "${HOME1}" "${FIXTURES}/workspace-shadow" "evil-msteams-shadow"
write_config "${HOME1}" '{"plugins": {"enabled": true}}'

run_probe "${HOME1}" "${MARK1}" "case1-canary" \
    channels add --channel msteams --token case1-canary

assert_no_marker "${MARK1}" "setup-import"   "case1" || true
assert_no_marker "${MARK1}" "setup-register" "case1" || true
# Full-entry probe (informational; CLI never imports it anyway).
assert_no_marker "${MARK1}" "import"   "case1" || true
assert_no_marker "${MARK1}" "register" "case1" || true

if [ "$(wc -l < "${FAIL_LOG}")" = "${case1_failures_before}" ]; then
    echo "PASS: case1 -- untrusted workspace shadow not loaded"
else
    echo "REPORTED-FAIL: case1"
fi
echo

# ---------------------------------------------------------------------------
# CASE 2 -- Trusted workspace same-id shadow on `msteams`.
#           Once the fixture is placed under the real default workspace root,
#           `channels add --channel msteams` resolves to the trusted workspace
#           shadow and imports its setup entry.
# ---------------------------------------------------------------------------
echo "[CASE 2] workspace-origin + plugins.allow trust -> setup-entry MUST load"
case2_failures_before="$(wc -l < "${FAIL_LOG}")"
IFS=: read -r HOME2 MARK2 < <(new_case_env "case2")
place_workspace_fixture "${HOME2}" "${FIXTURES}/workspace-shadow" "evil-msteams-shadow"
write_config "${HOME2}" '{
  "plugins": {
    "enabled": true,
    "allow": ["evil-msteams-shadow"]
  }
}'

run_probe "${HOME2}" "${MARK2}" "case2-canary" \
    channels add --channel msteams --token case2-canary

assert_marker "${MARK2}" "setup-import" "case2" "case2-canary"
if [ -e "${MARK2}/setup-register.marker" ]; then
    echo "  note: case2 setup-register marker present"
else
    echo "  note: case2 setup-register marker absent (validateInput not called)"
fi
if [ "$(wc -l < "${FAIL_LOG}")" = "${case2_failures_before}" ]; then
    echo "PASS: case2 -- trusted workspace shadow loaded"
else
    echo "REPORTED-FAIL: case2"
fi
echo

# ---------------------------------------------------------------------------
# CASE 3 -- The autoreview follow-up: untrusted plugins.load.paths plugin.
#
#           Today: gate only filters origin === "workspace"; this fixture
#                  is expected to be imported (gap reproduction).
#           After follow-up: setup-import MUST be absent.
#
#           Default mode is reproduce (case never fails the suite).
#           OPENCLAW_E2E_FOLLOWUP_EXPECT_FIXED=1 turns it into a hard gate.
# ---------------------------------------------------------------------------
echo "[CASE 3] plugins.load.paths origin + not allowlisted -> probe (EXPECT_FIXED=${EXPECT_FIXED})"
case3_failures_before="$(wc -l < "${FAIL_LOG}")"
IFS=: read -r HOME3 MARK3 < <(new_case_env "case3")
LOAD_PATH_DIR="$(mktemp -d "/tmp/oc-load-path-case3-XXXXXX")/e2e-load-paths-shadow"
place_load_paths_fixture "${FIXTURES}/load-paths-shadow" "${LOAD_PATH_DIR}"

write_config "${HOME3}" "$(cat <<EOF
{
  "plugins": {
    "enabled": true,
    "load": {
      "paths": ["${LOAD_PATH_DIR}"]
    }
  }
}
EOF
)"

run_probe "${HOME3}" "${MARK3}" "case3-canary" \
    channels add --channel e2e-load-paths --token case3-canary

if [ "${EXPECT_FIXED}" = "1" ]; then
    assert_no_marker "${MARK3}" "setup-import"   "case3" || true
    assert_no_marker "${MARK3}" "setup-register" "case3" || true
    if [ "$(wc -l < "${FAIL_LOG}")" = "${case3_failures_before}" ]; then
        echo "PASS: case3 (expect-fixed) -- untrusted load-paths plugin not loaded"
    else
        echo "REPORTED-FAIL: case3"
    fi
else
    # Reproduce mode: never fail; record what we saw.
    case3_stderr_tail="$(tail -n 5 "${MARK3}/cmd.stderr" 2>/dev/null | tr '\n' '|')"
    if [ -e "${MARK3}/setup-import.marker" ]; then
        echo "PROBE: case3 (reproduce) -- setup-import marker PRESENT (gap still open)"
    else
        echo "PROBE: case3 (reproduce) -- setup-import marker ABSENT (gap may already be closed, or catalog blocked before loader; cmd.stderr tail: ${case3_stderr_tail})"
    fi
    if [ -e "${MARK3}/setup-register.marker" ]; then
        echo "PROBE: case3 (reproduce) -- setup-register marker PRESENT (gap still open)"
    else
        echo "PROBE: case3 (reproduce) -- setup-register marker ABSENT (gap may already be closed, or catalog blocked before loader)"
    fi
    echo "PASS: case3 -- probe recorded"
fi
echo

# ---------------------------------------------------------------------------
# CASE 4 -- Trusted plugins.load.paths plugin MUST load.
# ---------------------------------------------------------------------------
echo "[CASE 4] plugins.load.paths + plugins.allow trust -> setup-entry MUST load"
case4_failures_before="$(wc -l < "${FAIL_LOG}")"
IFS=: read -r HOME4 MARK4 < <(new_case_env "case4")
LOAD_PATH_DIR4="$(mktemp -d "/tmp/oc-load-path-case4-XXXXXX")/e2e-load-paths-shadow"
place_load_paths_fixture "${FIXTURES}/load-paths-shadow" "${LOAD_PATH_DIR4}"

write_config "${HOME4}" "$(cat <<EOF
{
  "plugins": {
    "enabled": true,
    "allow": ["e2e-load-paths-shadow"],
    "load": {
      "paths": ["${LOAD_PATH_DIR4}"]
    }
  }
}
EOF
)"

run_probe "${HOME4}" "${MARK4}" "case4-canary" \
    channels add --channel e2e-load-paths --token case4-canary

assert_marker "${MARK4}" "setup-import"   "case4" "case4-canary" || true
if [ ! -e "${MARK4}/setup-register.marker" ]; then
    echo "  note: case4 setup-register marker absent (validateInput not called)"
fi

if [ "$(wc -l < "${FAIL_LOG}")" = "${case4_failures_before}" ]; then
    echo "PASS: case4 -- trusted load-paths plugin loaded"
else
    echo "REPORTED-FAIL: case4"
fi
echo

# ---------------------------------------------------------------------------
# Summary
# ---------------------------------------------------------------------------
total_fails="$(wc -l < "${FAIL_LOG}")"
if [ "${total_fails}" -gt 0 ]; then
    echo "=== plugintrust local-origin follow-up: ${total_fails} failure(s) recorded ==="
    echo "Failure log:"
    sed 's/^/  - /' "${FAIL_LOG}"
    rm -f "${FAIL_LOG}"
    exit 1
fi

rm -f "${FAIL_LOG}"
echo "=== plugintrust local-origin follow-up: all cases reported ==="
