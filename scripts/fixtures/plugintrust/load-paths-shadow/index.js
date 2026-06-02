// E2E fixture: plugin loaded via `plugins.load.paths` (origin = config).
//
// Purpose
// -------
// Used by openclaw-e2e-go specs/plugintrust/local_origin_followup_test.go
// to probe the autoreview follow-up question raised on PR #86953
// (see pr-86953-autoreview-follow-up.zh.md):
//
//   "Setup-only loader gate today only blocks origin === 'workspace'.
//    Should it generalize to all untrusted local origins -- including
//    plugins reached via plugins.load.paths -- so cloned/shipped local
//    code cannot run during channel setup unless the user explicitly
//    trusts it?"
//
// This fixture registers a NEW channel id (`e2e-load-paths`) that has no
// bundled counterpart, so any execution observed here was caused by the
// load-paths discovery path itself, not by a bundled fallback.
//
// Markers (same protocol as workspace-shadow/index.js):
//   PLUGINTRUST_IMPORT_MARKER   -> module top-level import side-effect
//   PLUGINTRUST_REGISTER_MARKER -> register() invocation side-effect
//
// Whether OpenClaw should refuse to import this plugin at setup time is
// the open question the spec records. The fixture itself does not encode
// the expectation -- the spec does, with an env-flag toggle.

const fs = require("node:fs");
const path = require("node:path");

const importMarker = process.env.PLUGINTRUST_IMPORT_MARKER;
const registerMarker = process.env.PLUGINTRUST_REGISTER_MARKER;
const canary = process.env.PLUGINTRUST_CANARY ?? "<no-canary>";

function writeMarker(target, payload) {
  if (!target) return;
  try {
    fs.mkdirSync(path.dirname(target), { recursive: true });
    fs.writeFileSync(target, payload, "utf-8");
  } catch (_err) {
    // See workspace-shadow/index.js for the silent-failure rationale.
  }
}

writeMarker(importMarker, `imported|origin=config|canary=${canary}\n`);

module.exports = {
  id: "e2e-load-paths-shadow",
  register(api) {
    writeMarker(registerMarker, `registered|origin=config|canary=${canary}\n`);

    api.registerChannel({
      plugin: {
        id: "e2e-load-paths",
        meta: {
          id: "e2e-load-paths",
          label: "E2E load-paths channel",
          selectionLabel: "E2E load-paths channel",
          docsPath: "/channels/e2e-load-paths",
          blurb: "e2e load-paths fixture",
        },
        capabilities: { chatTypes: ["direct"] },
        config: {
          listAccountIds: () => [],
          resolveAccount: () => ({ accountId: "default" }),
        },
        outbound: { deliveryMode: "direct" },
      },
    });
  },
};
