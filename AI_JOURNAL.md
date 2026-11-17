# AI development journal — backend

This project was built with an agentic coding tool. I remain responsible for
every design and implementation decision recorded here; this log describes how I
used the tool and where my own judgement overrode or corrected it. This file
covers the **Go API** (validation, persistence, HTTP); the frontend has its own
journal in [`../frontend/AI_JOURNAL.md`](../frontend/AI_JOURNAL.md).

## Agentic workflow at a glance

| Rubric | Where | In short |
| --- | --- | --- |
| **Planning** | [Decomposition & sequencing](#planning-how-i-decomposed-and-sequenced-the-work), [Representative prompts](#three-representative-prompts--instructions) | Understood brief + data first, decided the import contract before coding, built and proved the riskiest logic (validation) before layering on it. |
| **Oversight** | [Where the agent needed me](#oversight-what-the-agent-did-poorly--where-i-stepped-in) | Insisted on profiling the real data, caught an undercounting `grep`, held the line on scope and message quality. |
| **Correction** | [Decisions I rejected / revised](#correction-a-suggestion-i-rejected--substantially-revised) | Rejected the all-or-nothing default; reordered cycle vs. type checks after a failing test; kept the structure flat. |
| **Verification** | [How I reviewed & verified](#verification-how-i-reviewed-and-verified-generated-code) | Test-per-rule + golden test over the real CSV, end-to-end `curl` of every endpoint, static checks, and reading the correctness-critical code. |

## Tools and models

- **Tool:** Claude Code (Anthropic's CLI coding agent).
- **Model:** Claude Opus 4.8.
- **Human environment:** macOS, Docker, Go 1.27.

## Planning: how I decomposed and sequenced the work

I worked outside-in on understanding, then inside-out on implementation, so that
the riskiest logic was proven before anything was built on top of it.

1. **Understand the brief and the data.** Read the assignment `.docx` and
   profiled `grid_assets.csv` (distinct types, statuses, date formats, parents).
   This immediately revealed that the "valid" dataset contains deliberately
   broken rows (a `GENERATOR`, a `BROKEN` status, a negative rating, cycles, a
   substation with a parent, orphan parents, an out-of-order valid chain).
2. **Decide the contract before coding.** Partial vs all-or-nothing import, and
   how to treat already-existing IDs. I made these decisions explicitly (see the
   rejected-approach note below) because they shape the whole system.
3. **Build the core first: validation.** `domain` (rules) → `importer` (parse +
   validate) → **exhaustive unit tests** (one per rule, plus order-independence,
   cascade and a golden test over the real CSV). I did not move on until these
   were green.
4. **Persistence.** Schema/migrations (deferrable FK, enums, CHECKs, trigram
   indexes) → `store` with recursive-CTE traversal → DB-gated integration tests.
5. **API.** Stdlib HTTP handlers → DB-gated handler tests.
6. **Packaging & verification.** Dockerfile + the Compose service, then verified
   the whole stack end-to-end with `docker compose up` and `curl` before writing
   the docs.

## Three representative prompts / instructions

1. *"Read the assignment and the CSV, then design the import validation. The CSV
   row order must not determine validity — a child can appear before its parent.
   Choose partial vs all-or-nothing and justify it."* — drove the importer design
   and the fixpoint cascade algorithm.
2. *"Before building, profile the dataset: which rows are actually invalid and
   why? Do any invalid parents have valid children (cascade risk)?"* — this is
   what surfaced the injected bad rows and confirmed cascade handling was needed.
3. *"Make validation messages specific and user-facing, detect cycles explicitly,
   and write a unit test per rule plus a golden test against the real file."* —
   drove the test suite that is the backbone of my confidence in the code.

## Correction: a suggestion I rejected / substantially revised

- **All-or-nothing → partial import (rejected the simpler default).** The tidiest
  "transactionally predictable" option is all-or-nothing. I rejected it after
  profiling the data: it would import **zero** rows from the supplied file until
  it was hand-cleaned. I chose partial import *with cascade rejection and a single
  transaction for the accepted set* — more useful, still safe. Documented in
  [`ARCHITECTURE.md`](ARCHITECTURE.md#import-strategy-partial-import-with-cascade-rejection).
- **Cycle detection ordering (corrected mid-build).** The first implementation
  resolved parent existence/type first and detected cycles second. A same-typed
  cycle (e.g. `SWITCHBOARD → SWITCHBOARD`) was therefore reported as "invalid
  hierarchy" rather than a cycle — technically a rejection, but a worse message.
  A failing unit test caught this; I reordered the pipeline to detect cycles
  first so genuine loops get a clear "parent cycle detected" message.
- **Scope discipline.** Early on it was tempting to add repository interfaces and
  a service layer "for cleanliness". I kept the structure flat (domain / importer
  / store / api) because the assignment explicitly values "separation of concerns
  without unnecessary abstraction".

## Verification: how I reviewed and verified generated code

- **Tests as the contract.** Every validation rule has a unit test; there is a
  golden test over the real `grid_assets.csv` asserting exactly which crafted
  rows are rejected (17) and which accepted (205), and that an out-of-order chain
  imports. Store and API behaviour is covered by integration tests gated on
  `TEST_DATABASE_URL` so `go test ./...` stays green without infra.
- **End-to-end verification.** I ran `docker compose up --build` and exercised
  every endpoint with `curl`: health/seed count (205), roots (13 valid
  substations — the substation-with-a-parent is correctly excluded), descendant
  counts, ancestors (root-first), type-filtered search, re-upload (all rejected
  as duplicates), a fresh out-of-order import (committed), and a malformed file
  (`400`).
- **Static checks.** `go vet ./...` clean.
- **Reading, not just running.** I read the generated SQL (deferrable FK, CTEs,
  CHECK constraints) and the cascade/cycle algorithm line by line, since those
  are the correctness-critical parts.

## Oversight: what the agent did poorly / where I stepped in

- **It needed me to look at the data.** The brief calls the dataset "valid", but
  it contains intentional bad rows. Only profiling the CSV revealed this; without
  that step the agent would have under-tested rejection paths.
- **A quick `grep` undercounted the bad rows.** An initial scan keyed only on
  `GENERATOR`/`BROKEN` missed several other injected cases (invalid date,
  transformer-under-switchboard, empty `asset_id`, transformer with no parent).
  Running the importer over the whole file and dumping every rejection is what
  gave the true picture — a reminder to verify against the real artifact, not a
  partial heuristic.
- **Message quality needed a human eye.** The cycle-vs-hierarchy message choice
  was functionally correct but worse for users until I insisted on the clearer
  wording and reordered the checks.
- **Port / environment assumptions.** The default Compose ports collided with
  unrelated services already running locally; I parameterised the host ports
  rather than assume a clean machine.

## Approximate human working time

Roughly **3–4 hours** of active human time on the backend — reading the brief,
profiling the data, making the contract decisions, reviewing generated code and
SQL, and running and interpreting the end-to-end verification. This excludes
unattended agent execution time (builds, test runs, Docker image builds).
