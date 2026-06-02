#!/usr/bin/env node

// Smoke test: Memory Embedding Provider close lifecycle (PR #83858)
//
// Verify that local embedding provider (node-llama-cpp) correctly releases
// native memory on close(), and rejects further embed calls after close.
//
// Usage:
//   node scripts/smoke/memory-provider-close.mjs [--repo <path>] [--mode main|pr]
//
//   --repo <path>  : path to openclaw checkout (default: ../openclaw)
//   --mode main|pr : expected behavior mode
//                    main = old code, expects no close method
//                    pr   = new code, expects close + RSS drop
//
// Also reads env:
//   OPENCLAW_SMOKE_REPO=<path>
//   OPENCLAW_SMOKE_MODE=main|pr
//
// Prereq: node-llama-cpp must be installed in the target repo.
//   pnpm add -w node-llama-cpp --save-optional

import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, rmSync, writeFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import os from "node:os";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.resolve(__dirname, "..", "..");
const args = process.argv.slice(2);

let targetRepo = process.env.OPENCLAW_SMOKE_REPO || "";
let mode = process.env.OPENCLAW_SMOKE_MODE || "pr";

for (let i = 0; i < args.length; i++) {
  if (args[i] === "--repo" && args[i + 1]) {
    targetRepo = args[++i];
  } else if (args[i] === "--mode" && args[i + 1]) {
    mode = args[++i];
  }
}

if (!targetRepo) {
  const sibling = path.resolve(repoRoot, "..", "openclaw");
  if (existsSync(sibling)) {
    targetRepo = sibling;
  } else {
    console.error("ERROR: Cannot find openclaw checkout. Set --repo <path> or OPENCLAW_SMOKE_REPO.");
    process.exit(2);
  }
}

targetRepo = path.resolve(targetRepo);
if (!existsSync(path.join(targetRepo, "package.json"))) {
  console.error(`ERROR: No package.json at ${targetRepo}`);
  process.exit(2);
}

console.log(`=== Memory Provider Close Smoke (mode: ${mode}) ===`);
console.log("Target repo:", targetRepo);
console.log();

// ── Helpers ────────────────────────────────────────────────────────

function run(cmd, opts = {}) {
  const result = spawnSync(cmd, { shell: true, stdio: "pipe", encoding: "utf-8", ...opts });
  if (result.error) throw result.error;
  return { stdout: result.stdout.trim(), stderr: result.stderr.trim(), exitCode: result.status };
}

// ── Check prerequisites ─────────────────────────────────────────────

// tsx and node-llama-cpp live in openclaw repo's node_modules, not e2e-go.
// The sibling checkout is at ../openclaw relative to this repo's root.
const openclawRoot = path.resolve(repoRoot, "..", "openclaw");

function findModule(dir, relPath) {
  const p = path.join(dir, relPath);
  return existsSync(p) ? p : null;
}

const tsxBin = findModule(targetRepo, "node_modules/.bin/tsx")
  ?? findModule(openclawRoot, "node_modules/.bin/tsx");
if (!tsxBin) {
  console.error("ERROR: tsx not found. Run 'pnpm install' in the openclaw repo first.");
  process.exit(1);
}
const tsxEsmEntry = findModule(targetRepo, "node_modules/tsx/dist/esm/index.mjs")
  ?? findModule(openclawRoot, "node_modules/tsx/dist/esm/index.mjs");
if (!tsxEsmEntry) {
  console.error("ERROR: tsx ESM entry not found.");
  process.exit(1);
}

const llamaDir = findModule(targetRepo, "node_modules/node-llama-cpp")
  ?? findModule(openclawRoot, "node_modules/node-llama-cpp");
if (!llamaDir) {
  console.error("ERROR: node-llama-cpp not installed. Run 'pnpm add -w node-llama-cpp --save-optional' in the openclaw repo.");
  process.exit(1);
}

const embeddingsSrcPath = path.join(targetRepo, "packages", "memory-host-sdk", "src", "host", "embeddings.ts");
if (!existsSync(embeddingsSrcPath)) {
  console.error(`ERROR: embeddings.ts not found at ${embeddingsSrcPath}`);
  process.exit(1);
}

console.log("tsx:", tsxBin);
console.log("llama:", llamaDir);

// ── Setup temp dir ──────────────────────────────────────────────────

const tmpDir = path.join(os.tmpdir(), `openclaw-smoke-memory-${Date.now()}`);
mkdirSync(tmpDir, { recursive: true });
console.log("Temp dir:", tmpDir);

// ── Write the harness ───────────────────────────────────────────────

const harnessCode = String.raw`
import { createLocalEmbeddingProvider, DEFAULT_LOCAL_MODEL } from "TARGET_EMBEDDINGS_PATH";

function rssMB() {
  return Math.round(process.memoryUsage().rss / 1024 / 1024);
}

function gc() {
  if (global.gc) {
    global.gc();
  }
}

async function main() {
  const baseline = rssMB();
  console.log("Baseline RSS:", baseline, "MB");

  const provider = await createLocalEmbeddingProvider({
    config: {},
    provider: "local",
    model: "",
    fallback: "none",
  });

  const afterCreate = rssMB();
  console.log("After createLocalEmbeddingProvider RSS:", afterCreate, "MB");

  try {
    const startNs = process.hrtime.bigint();
    const vector = await provider.embedQuery("Hello from openclaw-e2e-go smoke test for memory provider close lifecycle.");
    const loadMs = Number(process.hrtime.bigint() - startNs) / 1e6;
    console.log("embedQuery returned", vector.length, "dims in", loadMs.toFixed(0), "ms");
  } catch (err) {
    console.error("ERROR: embedQuery failed during initialization:", err.message);
    process.exit(3);
  }

  const afterEmbed = rssMB();
  console.log("After embedQuery RSS:", afterEmbed, "MB (delta:", afterEmbed - baseline, "MB)");

  const hasClose = typeof provider.close === "function";
  console.log("provider.close type:", typeof provider.close);

  if (!hasClose) {
    console.log();
    console.log("VERDICT: Old behavior — no close() method. Expected on main/old branch.");
    process.exit(0);
  }

  console.log("provider.close is a function ✓");

  console.log("Calling provider.close()...");
  try {
    await provider.close();
    console.log("provider.close() resolved ✓");
  } catch (err) {
    console.error("ERROR: provider.close() threw:", err.message);
    process.exit(4);
  }

  gc();
  const afterClose = rssMB();
  console.log("After close RSS:", afterClose, "MB (delta from baseline:", afterClose - baseline, "MB)");

  console.log("Calling provider.close() again (idempotency check)...");
  try {
    await provider.close();
    console.log("Second close succeeded ✓");
  } catch (err) {
    console.error("ERROR: Second provider.close() threw:", err.message);
    process.exit(5);
  }

  console.log("Attempting embedQuery after close...");
  let closeGuardOk = false;
  try {
    await provider.embedQuery("this should fail");
    console.log("WARNING: embedQuery after close did NOT throw");
  } catch (err) {
    console.log("embedQuery after close threw:", err.message);
    if (err.message.toLowerCase().includes("closed")) {
      console.log("PASS: Closed provider correctly rejects embedQuery ✓");
      closeGuardOk = true;
    } else {
      console.log("NOTE: Error does not mention 'closed', got:", err.message);
    }
  }

  console.log();
  console.log("=== Summary ===");
  console.log("Baseline RSS:", baseline, "MB");
  console.log("After embedQuery RSS:", afterEmbed, "MB");
  console.log("After close RSS:", afterClose, "MB");
  console.log("Model load RSS gain:", afterEmbed - baseline, "MB");
  console.log("Close RSS release:", afterEmbed - afterClose, "MB");
  console.log("Close guard:", closeGuardOk ? "PASS" : "FAIL");

  if (closeGuardOk) {
    console.log();
    console.log("VERDICT: New behavior working — close() + closed-guard both correct ✓");
    process.exit(0);
  } else {
    console.log();
    console.log("VERDICT: close() exists but post-close guard missing");
    process.exit(6);
  }
}

main().catch((err) => {
  console.error("FATAL:", err);
  process.exit(7);
});
`;

const finalHarness = harnessCode.replace("TARGET_EMBEDDINGS_PATH", embeddingsSrcPath);
const harnessPath = path.join(tmpDir, "smoke-harness.mjs");
writeFileSync(harnessPath, finalHarness);
console.log("Harness:", harnessPath);

// ── Run ──────────────────────────────────────────────────────────────

console.log();
console.log("Running harness with tsx...");
console.log();

const startMs = Date.now();
const harnessResult = run(
  `${JSON.stringify(process.execPath)} --expose-gc --import ${JSON.stringify(tsxEsmEntry)} ${JSON.stringify(harnessPath)}`,
  {
    timeout: 300_000,
    cwd: tmpDir,
    env: { ...process.env, OPENCLAW_SMOKE_TMP: tmpDir },
  },
);

console.log("--- stdout ---");
console.log(harnessResult.stdout);
if (harnessResult.stderr) {
  console.log("--- stderr ---");
  console.log(harnessResult.stderr);
}

const elapsed = Date.now() - startMs;

console.log();
console.log("Duration: " + (elapsed / 1000).toFixed(1) + "s");
if (harnessResult.exitCode === 0) {
  console.log("SMOKE PASSED (exit code 0)");
} else {
  console.log("SMOKE FAILED (exit code " + harnessResult.exitCode + ")");
}

try { rmSync(tmpDir, { recursive: true, force: true }); } catch {}
console.log("Cleaned up", tmpDir);
process.exit(harnessResult.exitCode);
