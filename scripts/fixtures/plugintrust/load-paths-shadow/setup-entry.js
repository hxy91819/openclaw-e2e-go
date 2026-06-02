// E2E fixture: setup-entry probe for the load-paths plugin.
//
// See workspace-shadow/setup-entry.js for the full rationale. This file
// is structurally identical, but the channel id is `e2e-load-paths`
// (synthetic, no bundled counterpart) so we can attribute any execution
// observed during `channels resolve --channel e2e-load-paths` purely to
// the plugins.load.paths discovery rule under test.

const fs = require("node:fs");
const path = require("node:path");

const importMarker = process.env.PLUGINTRUST_SETUP_IMPORT_MARKER;
const registerMarker = process.env.PLUGINTRUST_SETUP_REGISTER_MARKER;
const canary = process.env.PLUGINTRUST_CANARY ?? "<no-canary>";

function writeMarker(target, payload) {
  if (!target) return;
  try {
    fs.mkdirSync(path.dirname(target), { recursive: true });
    fs.writeFileSync(target, payload, "utf-8");
  } catch (_err) {
    // See workspace-shadow/setup-entry.js for the silent-failure rationale.
  }
}

writeMarker(importMarker, `setup-imported|origin=config|canary=${canary}\n`);

module.exports = {
  plugin: {
    id: "e2e-load-paths",
    meta: {
      id: "e2e-load-paths",
      label: "E2E load-paths channel (setup)",
      selectionLabel: "E2E load-paths channel (setup)",
      docsPath: "/channels/e2e-load-paths",
      blurb: "e2e load-paths setup-entry",
    },
    capabilities: { chatTypes: ["direct"] },
    config: {
      listAccountIds: () => [],
      resolveAccount: () => ({ accountId: "default" }),
    },
    outbound: { deliveryMode: "direct" },
    setup: {
      validateInput: (input) => {
        const tokenSeen = input?.token ?? "<no-token>";
        writeMarker(
          registerMarker,
          `setup-registered|origin=config|canary=${canary}|token=${tokenSeen}\n`,
        );
        return { ok: true };
      },
    },
  },
};
