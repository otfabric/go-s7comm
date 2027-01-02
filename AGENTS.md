# AGENTS.md — go-s7comm

## What this is

Pure Go client for the classic Siemens S7 communication protocol on [go-cotp](https://github.com/otfabric/go-cotp): read/write, discovery, rack/slot probing, SZL diagnostics and block upload. Package `server` is an in-memory S7 server for tests (setup, Read Var, Write Var, with the Siemens item and error codes). Package `project` reads data blocks, types and tags from TIA Portal exports, offline; package `gen` writes Go code from that, and generated code reads, and writes listed values, with package `typed` (ADR 0004). Package `permit` decides from an export which values may be written by name, and writes nothing ([ADR 0006](docs/adr/0006-s7commplus-writes.md)). Package `twin` makes a simulated controller for tests from a project (ADR 0005). Module `plus/` (own `go.mod` and version) opens S7commPlus sessions over TLS; `plus/gen` writes code from a `project.Project` for its runtime `plus/typed` (ADR 0002, slice 6). The classic packages do not import module `plus`, and of them its product packages take only `project` (ADR 0006); tests of `plus` also take `gen`. Consumed by [s7commctl](https://github.com/otfabric/s7commctl). Profile: **protocol-library**. Nothing is certified; see LIMITATIONS.md.

## Organisation standards

This repository follows **otfabric/engineering policy 1.12**, profile **protocol-library** (`.otfabric/policy.yaml`, mode `enforce`). Organisation skills: `otfabric` Claude Code plugin. Where this file and the organisation standards disagree, this file wins here — say so in your report.

## Where the truth lives

| Question | Source |
|---|---|
| Public API | API.md |
| Errors, `ReadResult` statuses, context and reconnect semantics | ERRORS.md |
| Scope not implemented, verification | LIMITATIONS.md |
| Logging | OBSERVABILITY.md |
| Layers, concurrency | ARCHITECTURE.md |
| Test tiers | TESTING.md |
| Peers, results | INTEROPERABILITY.md |
| Feature verification | docs/FEATURE-STATUS.md |
| Plan for tests with physical controllers (proposed, not approved) | docs/CONTROLLER-VALIDATION.md |
| Plans, gaps and the baseline they start from | docs/ROADMAP.md, docs/GAP-ANALYSIS.md |
| Decisions that are hard to reverse | docs/adr/ |
| Recorded traffic of real CPUs (sources, devices) | testdata/captures/README.md |
| S7commPlus: API, evidence, release notes | plus/README.md, plus/RELEASE.md |
| Release history | RELEASE.md |

## Hard rules

1. Never lower the go-ci `coverage-min` (90, the profile floor), add lint suppressions, or skip/delete tests to make CI pass.
2. Never invent protocol semantics or claim support beyond recorded evidence.
3. TPKT belongs to go-cotp: this module does not import go-tpkt directly.
4. Exported API changes are breaking for s7commctl: this library stays on v0 or v1.
5. Writes and scans act on real equipment: keep their defaults conservative (SECURITY.md).
6. No new runtime dependency without an ADR.
7. Siemens' XML schemas never come into this repository, a log or an artifact: they are in the private otfabric/tia-portal-openness-schema (`.openness-schemas/` is ignored by git).

## Commands

| When you change… | Run |
|---|---|
| anything | `make check` |
| interop-relevant behaviour | `make interop` (Docker; images pinned in the Makefile) |
| `gen/`, `plus/gen/` or their samples | `make generate generate-check` |
| `project/xml.go`, `project/grammar.go` or the pinned schemas (`OPENNESS_REF`) | `make openness-schemas openness-generate openness-check` (needs access to the private repository, and `xmllint`) |
| `permit/testdata/line/` or the digests of `permit` | `python3 -I permit/testdata/reference.py --enter`, and look at what changed |
| `plus/` | `make plus`, `make plus-interop`, `make plus-harness` (Docker) |

## Definition of Done

`make check` green; tests for new behaviour including error paths; fuzz target for any new decoder; docs updated in the same change; RELEASE.md section for user-visible changes.

## Git and releases

Branches and PRs. Do not push to `main`, tag or run the Release workflow unless the maintainer asks in the session.
