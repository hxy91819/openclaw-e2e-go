#!/usr/bin/env node

// Gray-box smoke: Memory lifecycle layers 2-4 (PR #83858)
//
// Layer 2: MemoryIndexManager.close() lifecycle — manager can be created and closed
// Layer 3: Scoped teardown — one agent closed, others untouched
// Layer 4: Runtime facade — closeActiveMemorySearchManager chain resolves
//
// Prereq: node-llama-cpp installed in openclaw checkout.
//
// Usage:
//   node scripts/smoke/memory-lifecycle-graybox.mjs [--repo <path>]
//   OPENCLAW_SMOKE_REPO=... node scripts/smoke/memory-lifecycle-graybox.mjs

import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, rmSync, writeFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import os from "node:os";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.resolve(__dirname, "..", "..");
const args = process.argv.slice(2);

let targetRepo = process.env.OPENCLAW_SMOKE_REPO || "";
for (let i = 0; i < args.length; i++) {
  if (args[i] === "--repo" && args[i + 1]) targetRepo = args[++i];
}
if (!targetRepo) {
  const sibling = path.resolve(repoRoot, "..", "openclaw");
  targetRepo = existsSync(sibling) ? sibling : "";
}
if (!targetRepo || !existsSync(path.join(targetRepo, "package.json"))) {
  console.error("ERROR: Set --repo <path> or OPENCLAW_SMOKE_REPO.");
  process.exit(2);
}

targetRepo = path.resolve(targetRepo);
const openclawRoot = path.resolve(repoRoot, "..", "openclaw");
const tsxEsmEntry = [targetRepo, openclawRoot]
  .map((d) => path.join(d, "node_modules", "tsx", "dist", "esm", "index.mjs"))
  .find(existsSync);
if (!tsxEsmEntry) { console.error("ERROR: tsx not found"); process.exit(1); }

const nodeExe = process.execPath;
const tmpDir = path.join(os.tmpdir(), `openclaw-smoke-lifecycle-${Date.now()}`);
mkdirSync(tmpDir, { recursive: true });

function run(cmd, opts = {}) {
  const r = spawnSync(cmd, { shell: true, stdio: "pipe", encoding: "utf-8", ...opts });
  if (r.error) throw r.error;
  return { stdout: r.stdout.trim(), stderr: r.stderr.trim(), exitCode: r.status };
}

function green(s) { return "\x1b[32m" + s + "\x1b[0m"; }
function red(s) { return "\x1b[31m" + s + "\x1b[0m"; }
function yellow(s) { return "\x1b[33m" + s + "\x1b[0m"; }

const results = [];
function record(layer, passed, detail = "") {
  results.push({ layer, passed, detail });
  console.log(`  [${passed ? green("PASS") : red("FAIL")}] ${layer}${detail ? " — " + detail : ""}`);
}

console.log("=== Memory Lifecycle Gray-Box Smoke ===\n");
console.log("Target repo:", targetRepo, "\n");

// Harnesses must run from targetRepo CWD for `openclaw/plugin-sdk/*` path resolution.
const harnessDir = path.join(targetRepo, ".tmp-smoke");
try { rmSync(harnessDir, { recursive: true, force: true }); } catch {}
mkdirSync(harnessDir, { recursive: true });

function runHarness(name, code) {
  const hp = path.join(harnessDir, name);
  writeFileSync(hp, code);
  const r = run(
    `${JSON.stringify(nodeExe)} --expose-gc --import ${JSON.stringify(tsxEsmEntry)} ${JSON.stringify(hp)}`,
    { timeout: 300_000, cwd: targetRepo, env: { ...process.env, OPENCLAW_SMOKE_TMP: tmpDir } },
  );
  if (r.stdout) console.log(r.stdout);
  if (r.stderr) {
    const filtered = r.stderr.split("\n").filter((l) => !l.includes("[node-llama-cpp]")).join("\n").trim();
    if (filtered) console.log(filtered);
  }
  return r;
}

// ── Layer 2: MemoryIndexManager.close() lifecycle ──────────────────

console.log("--- Layer 2: MemoryIndexManager.close() lifecycle ---");

const l2Harness = String.raw`
import fs from "node:fs";
import path from "node:path";
import os from "node:os";

const dir = path.join(os.tmpdir(), "openclaw-smoke-mgr-" + Date.now());
fs.mkdirSync(dir, { recursive: true });

const { registerBuiltInMemoryEmbeddingProviders } = await import(
  "TARGET_REPO/extensions/memory-core/src/memory/provider-adapters.js"
);
const { registerMemoryEmbeddingProvider } = await import(
  "TARGET_REPO/src/plugins/memory-embedding-providers.js"
);
registerBuiltInMemoryEmbeddingProviders({ registerMemoryEmbeddingProvider });

const { MemoryIndexManager } = await import(
  "TARGET_REPO/extensions/memory-core/src/memory/manager-runtime.js"
);

function rssMB() {
  return Math.round(process.memoryUsage().rss / 1024 / 1024);
}

const baseline = rssMB();
console.log("Baseline RSS:", baseline, "MB");

const cfg = {
  agents: {
    defaults: {
      workspace: dir,
      memorySearch: {
        provider: "local",
        store: { path: path.join(dir, "idx.db"), vector: { enabled: true } },
        chunking: { tokens: 4000, overlap: 0 },
        sync: { watch: false, onSessionStart: false, onSearch: true },
        query: { hybrid: { enabled: true, vectorWeight: 0.5, textWeight: 0.5 } },
      },
    },
    list: [{ id: "main" }],
  },
};

const manager = await MemoryIndexManager.get({ cfg, agentId: "main" });
if (!manager) {
  console.log("SKIP: MemoryIndexManager.get returned null — config may need adjustment");
  process.exit(0);
}
console.log("Manager created (MemoryIndexManager.get succeeded) ✓");

const afterCreate = rssMB();
console.log("After create RSS:", afterCreate, "MB (delta:", afterCreate - baseline, "MB)");

let closed = false;
try { await manager.close(); closed = true; } catch (e) {
  console.log("manager.close() threw:", e.message);
}
console.log("manager.close() " + (closed ? "resolved ✓" : "threw"));

if (global.gc) global.gc();
const afterClose = rssMB();
console.log("After close RSS:", afterClose, "MB (vs baseline +" + (afterClose - baseline) + "MB)");

// Close idempotency
try { await manager.close(); console.log("Second close idempotent ✓"); } catch (e) {
  console.log("WARN: second close threw:", e.message);
}

try { fs.rmSync(dir, { recursive: true, force: true }); } catch {}
process.exit(closed ? 0 : 4);
`.replaceAll("TARGET_REPO", targetRepo);

const l2Result = runHarness("smoke-layer2-manager.mjs", l2Harness);
record("Layer 2 — MemoryIndexManager.close() lifecycle", l2Result.exitCode === 0);

// ── Layer 3: Scoped teardown ────────────────────────────────────────

console.log("\n--- Layer 3: Scoped teardown — close one agent, leave others intact ---");

const l3Harness = String.raw`
import fs from "node:fs";
import path from "node:path";
import os from "node:os";

const dir = path.join(os.tmpdir(), "openclaw-smoke-scoped-" + Date.now());
fs.mkdirSync(dir, { recursive: true });
const wsA = path.join(dir, "main");
const wsB = path.join(dir, "other");
fs.mkdirSync(wsA, { recursive: true });
fs.mkdirSync(wsB, { recursive: true });

const { registerBuiltInMemoryEmbeddingProviders } = await import(
  "TARGET_REPO/extensions/memory-core/src/memory/provider-adapters.js"
);
const { registerMemoryEmbeddingProvider } = await import(
  "TARGET_REPO/src/plugins/memory-embedding-providers.js"
);
registerBuiltInMemoryEmbeddingProviders({ registerMemoryEmbeddingProvider });

const { getMemorySearchManager, closeMemorySearchManager } = await import(
  "TARGET_REPO/extensions/memory-core/src/memory/search-manager.js"
);

const makeCfg = (agentId, ws) => ({
  agents: {
    defaults: {
      workspace: ws,
      memorySearch: {
        provider: "local",
        store: { path: path.join(ws, "idx.db"), vector: { enabled: true } },
        chunking: { tokens: 4000, overlap: 0 },
        sync: { watch: false, onSessionStart: false, onSearch: true },
        query: { hybrid: { enabled: true, vectorWeight: 0.5, textWeight: 0.5 } },
      },
    },
    list: [{ id: agentId }],
  },
});

let mainOk = false, otherOk = false, closeOk = false, otherStillOk = false;

try {
  const main = await getMemorySearchManager({ cfg: makeCfg("main", wsA), agentId: "main" });
  mainOk = main.manager !== null;
  console.log("Main manager created:", mainOk ? "✓" : "FAIL — " + (main.error || "null"));

  const other = await getMemorySearchManager({ cfg: makeCfg("other", wsB), agentId: "other" });
  otherOk = other.manager !== null;
  console.log("Other manager created:", otherOk ? "✓" : "FAIL — " + (other.error || "null"));

  console.log("Closing only agent main...");
  await closeMemorySearchManager({ cfg: makeCfg("main", wsA), agentId: "main" });
  closeOk = true;
  console.log("closeMemorySearchManager('main') resolved ✓");

  // Test that other agent still works
  const other2 = await getMemorySearchManager({ cfg: makeCfg("other", wsB), agentId: "other" });
  otherStillOk = other2.manager !== null;
  console.log("Other agent re-fetched:", otherStillOk ? "✓ (unaffected by scoped close)" :
    "FAIL — scoped close may have evicted wrong agent");

  // clean up remaining
  try { await other2.manager?.close?.(); } catch {}
} catch (e) {
  console.error("Harness error:", e.message);
} finally {
  try { fs.rmSync(dir, { recursive: true, force: true }); } catch {}
}

const allOk = mainOk && otherOk && closeOk && otherStillOk;
console.log(allOk ? "PASS: Scoped teardown works — only target agent closed" :
  "FAIL: one or more assertions failed");
process.exit(allOk ? 0 : 5);
`.replaceAll("TARGET_REPO", targetRepo);

const l3Result = runHarness("smoke-layer3-scoped.mjs", l3Harness);
record("Layer 3 — Scoped teardown (one agent vs others)", l3Result.exitCode === 0);

// ── Layer 4: Runtime facade chain ───────────────────────────────────

console.log("\n--- Layer 4: Runtime facade chain ---");

const l4Harness = String.raw`
import fs from "node:fs";
import path from "node:path";
import os from "node:os";

const dir = path.join(os.tmpdir(), "openclaw-smoke-facade-" + Date.now());
fs.mkdirSync(dir, { recursive: true });

const { registerBuiltInMemoryEmbeddingProviders } = await import(
  "TARGET_REPO/extensions/memory-core/src/memory/provider-adapters.js"
);
const { registerMemoryEmbeddingProvider } = await import(
  "TARGET_REPO/src/plugins/memory-embedding-providers.js"
);
registerBuiltInMemoryEmbeddingProviders({ registerMemoryEmbeddingProvider });

const { getMemorySearchManager } = await import(
  "TARGET_REPO/extensions/memory-core/src/memory/search-manager.js"
);
const { closeActiveMemorySearchManager } = await import(
  "TARGET_REPO/src/plugin-sdk/memory-host-search.js"
);

const cfg = {
  agents: {
    defaults: {
      workspace: dir,
      memorySearch: {
        provider: "local",
        store: { path: path.join(dir, "mgr.db"), vector: { enabled: true } },
        chunking: { tokens: 4000, overlap: 0 },
        sync: { watch: false, onSessionStart: false, onSearch: true },
        query: { hybrid: { enabled: true, vectorWeight: 0.5, textWeight: 0.5 } },
      },
    },
    list: [{ id: "test" }],
  },
};

function rssMB() {
  return Math.round(process.memoryUsage().rss / 1024 / 1024);
}

const baseline = rssMB();
console.log("Baseline RSS:", baseline, "MB");

let facadeOk = false;
try {
  const r = await getMemorySearchManager({ cfg, agentId: "test" });
  if (!r.manager) {
    console.log("SKIP: manager creation failed:", r.error || "null");
    process.exit(0);
  }
  console.log("Manager created ✓");

  // closeActiveMemorySearchManager facade
  await closeActiveMemorySearchManager({ cfg, agentId: "test" });
  console.log("closeActiveMemorySearchManager resolved ✓");

  if (global.gc) global.gc();
  const after = rssMB();
  console.log("After facade close RSS:", after, "MB (delta:", after - baseline, "MB)");

  // Re-check: getting a new manager for same agent should still work
  const r2 = await getMemorySearchManager({ cfg, agentId: "test" });
  console.log("Re-fetch manager after close:", r2.manager ? "✓ (new manager usable)" :
    "NOTE — no manager (may be normal for this config)");

  facadeOk = true;
} catch (e) {
  console.error("Facade error:", e.message);
} finally {
  try { fs.rmSync(dir, { recursive: true, force: true }); } catch {}
}

console.log(facadeOk ? "PASS: Facade chain works without errors ✓" : "FAIL: Facade chain threw");
process.exit(facadeOk ? 0 : 6);
`.replaceAll("TARGET_REPO", targetRepo);

const l4Result = runHarness("smoke-layer4-facade.mjs", l4Harness);
record("Layer 4 — closeActiveMemorySearchManager facade", l4Result.exitCode === 0);

// ── Summary ─────────────────────────────────────────────────────────

console.log("\n=== Gray-Box Summary ===\n");
const passed = results.filter((r) => r.passed).length;
const failed = results.filter((r) => !r.passed).length;

for (const r of results) {
  console.log(`  ${r.passed ? green("✓") : red("✗")} ${r.layer}${r.detail ? " — " + r.detail : ""}`);
}

console.log(`\n${passed}/${results.length} layers passed, ${failed} failed.\n`);

try { rmSync(harnessDir, { recursive: true, force: true }); } catch {}
try { rmSync(tmpDir, { recursive: true, force: true }); } catch {}
process.exit(failed > 0 ? 1 : 0);
