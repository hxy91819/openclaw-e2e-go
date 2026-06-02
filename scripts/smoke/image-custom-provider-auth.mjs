#!/usr/bin/env node

// Smoke test: custom provider config apiKey is honored for image tool auto-discovery (#85570)
//
// This bug is fixed in image-tool model preflight (resolveImageModelConfigForTool).
// Pure black-box gateway checks do not cover deferred image-tool execute auth, so this
// smoke script runs the main-repo proof test against a target OpenClaw checkout.
//
// Usage:
//   node scripts/smoke/image-custom-provider-auth.mjs [--repo <path>]
//
// Also reads env:
//   OPENCLAW_SMOKE_REPO=<path>
//   OPENCLAW_E2E_TARGET_REPO=<path>   (fallback)

import { spawnSync } from "node:child_process";
import { existsSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const e2eRoot = path.resolve(__dirname, "..", "..");
const args = process.argv.slice(2);

function resolveTargetRepo() {
  for (const source of [process.env.OPENCLAW_SMOKE_REPO, process.env.OPENCLAW_E2E_TARGET_REPO]) {
    if (source?.trim()) {
      return path.resolve(source.trim());
    }
  }
  for (let i = 0; i < args.length; i++) {
    if (args[i] === "--repo" && args[i + 1]) {
      return path.resolve(args[++i]);
    }
  }
  const sibling = path.resolve(e2eRoot, "..", "openclaw");
  if (existsSync(path.join(sibling, "package.json"))) {
    return sibling;
  }
  return "";
}

function run(label, command, commandArgs, options = {}) {
  const result = spawnSync(command, commandArgs, {
    encoding: "utf8",
    stdio: "pipe",
    ...options,
  });
  if (result.status !== 0) {
    process.stderr.write(`\n[FAIL] ${label}\n`);
    if (result.stdout) {
      process.stderr.write(result.stdout);
    }
    if (result.stderr) {
      process.stderr.write(result.stderr);
    }
    process.exit(result.status ?? 1);
  }
  process.stdout.write(`[PASS] ${label}\n`);
  if (result.stdout.trim()) {
    process.stdout.write(`${result.stdout.trim()}\n`);
  }
}

const targetRepo = resolveTargetRepo();
if (!targetRepo || !existsSync(path.join(targetRepo, "package.json"))) {
  process.stderr.write(
    "ERROR: Cannot find OpenClaw checkout. Set --repo <path>, OPENCLAW_SMOKE_REPO, or OPENCLAW_E2E_TARGET_REPO.\n",
  );
  process.exit(2);
}

const proofTest = "src/agents/tools/image-tool.custom-provider-auth.proof.test.ts";
const proofPath = path.join(targetRepo, proofTest);
if (!existsSync(proofPath)) {
  process.stderr.write(
    `ERROR: Missing proof test at ${proofTest}. Target checkout must include the #85570 proof test.\n`,
  );
  process.exit(2);
}

const vitestRunner = path.join(targetRepo, "scripts", "run-vitest.mjs");
if (!existsSync(vitestRunner)) {
  process.stderr.write(`ERROR: Missing ${vitestRunner}\n`);
  process.exit(2);
}

console.log("=== Image Custom Provider Auth Smoke (#85570) ===");
console.log("Target repo:", targetRepo);
console.log("Proof test:", proofTest);
console.log();

run("image custom-provider auth proof test", "node", [vitestRunner, proofTest], {
  cwd: targetRepo,
});

console.log("\nSmoke complete: config-backed custom provider auth is honored for image tool auto-discovery.");
