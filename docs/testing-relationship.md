# Testing Relationship with Main Repo

This document explains how `openclaw-e2e-go` complements the OpenClaw main repository tests.

## Scope split

Main repo test lanes remain the primary source-level quality gates:

- `pnpm test` for unit and in-process integration
- `pnpm test:e2e` for in-repo gateway smoke and integration behavior
- `pnpm test:live` for live provider/model paths

`openclaw-e2e-go` is a separate black-box lane for command-path validation.

## What `openclaw-e2e-go` should cover

- CLI-driven black-box regressions (`pnpm openclaw ...`)
- Historical user-visible command failures
- Output-based assertions, including forbidden log lines
- Environment-isolated command execution (for example per-case temp `OPENCLAW_HOME`)

## What should stay in the main repo

- Internal logic assertions on functions, modules, and contracts
- Fast deterministic unit/integration coverage
- Most day-to-day CI gates

## Complement, not replacement

- Main repo tests prove internal correctness quickly.
- `openclaw-e2e-go` proves real command behavior from outside the process.
- For high-risk command-path changes, both layers are expected.
