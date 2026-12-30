# Tasks: spec 042, What cloud machines cost

Status: Draft, 2026-12-30. Waits for the user's approval, with `plan.md`.

- **[P]** can run beside the task before it. **[A]** can be done by a subagent.
- `contract-guardian` runs before each commit under `core/` or `providers/`.
- Each task's commit closes its issue and is pushed to `spec-042`.

## Foundations

### T001: The trials
- **Do:** on staging, read-only: what the journal says of starts and stops beside Google's log; what Google tells a machine about its type and disk;
  what the kubelet counts as received, and what reading it costs. Off staging: a key limited to the price list, and the list read page by page with its peak memory.
- **Files:** `testdata/trials/`, `testdata/t001-results.md`.
- **Verify:** each has a result with numbers. The journal's hours are within 5 minutes of Google's log at each end, for all seven machines. A decision that fails is changed and
  brought to the user before any building.

### T002: ADR 0040, prices from a provider [P] [A]
- **Files:** `docs/decisions/0040-*.md`, `docs/build-vs-adopt.md`.
- **Verify:** `contract-guardian` finds no conflict with the constitution.

## Counting

### T003: The metered expense
- **Do:** decision 1: the type, its checks, and the pure pricing functions.
- **Files:** `core/cost/metered.go`, `core/resource/expense.go`, `api/`.
- **Verify:** table tests: part hours, a price that ends mid-month, one price for several machines, shared ones; the parts add up exactly; expenses that exist price as before.

### T004: On, off and not known
- **Do:** decisions 2 to 5: the sample, the migration, the agent's starts and stops, received bytes, and the analysis with its new line.
- **Files:** `core/reconcile/costcollector.go`, `costgaps.go`, `core/store/sqlite/`, `core/cost/analysis/`, `providers/application/openchoreo/sampler.go`, `agent/run/`.
- **Verify:** criteria 1 and 2, with a clock in tests and on kind with a stopped node; the lines still add up to the total; a restart of `serendipd` alone leaves no hour not known;
  a rolled-up day gives the same amounts; without a `gib` price the kubelet isn't asked.

## Prices

### T005: Which cloud machine it is
- **Do:** decision 6.
- **Files:** `agent/discover/cloud.go`, `core/resource/`, `api/`.
- **Verify:** tests with a fake Google address; on the L480 nothing is asked; on staging all seven types and the zone are right.

### T006: Google's prices
- **Do:** decisions 7 and 8.
- **Files:** `core/reconcile/`, `providers/pricing/googlecloud/`, `api/`.
- **Verify:** criteria 3 and 4; a type that isn't in the list gets no price; the key is in no log, store or Activity entry; `core` and `api` build without the package.

## The bill and the credit

### T007: The bill
- **Do:** decisions 9 to 11.
- **Files:** `core/resource/cloudbill.go`, `core/cost/`, `core/cost/analysis/`, `api/`.
- **Verify:** criterion 6, with odd totals and a period with hours not known; undoing gives the earlier figures back; an overlapping bill or one from yesterday is refused.

### T008: The credit and its alert [P]
- **Do:** decision 12.
- **Files:** `core/cost/`, `core/reconcile/budgets.go`, `core/notify/`.
- **Verify:** criterion 7; each warning is sent once, a restart included; a forecast isn't made from less than the settings' least hours.

### T009: Another currency, the CLI and assistants
- **Do:** decision 13; prices, bills, credit and currency in the CLI; reading them for assistants.
- **Files:** `core/resource/insights.go`, `api/costs_handler.go`, `api/catalog/`, `cmd/serendip/`.
- **Verify:** criteria 9 and 10; the parity test; an assistant can write none of it.

## The console

### T010: The mockup
- **Do:** a clickable mockup: adding cloud prices, the Costs page with what a size costs and machines that are off, the bill beside Serendip's figure, the credit, the currency.
- **Files:** `mockup.html`.
- **Verify:** the user accepts it. T011 waits for that.

### T011: The pages
- **Files:** `ui/src/screens/Costs.tsx`, `ui/src/screens/costs/`.
- **Verify:** the console's checks and its size limit; the pages in a browser against a real cluster.

## Closing

### T012: Cost and docs [A]
- **Do:** idle memory and CPU before and after, a year's answer before and after; the cost guide, the docs the spec names, the risks.
- **Files:** `docs/`, `profiles/edge-1/bench/results/`.
- **Verify:** criterion 8 with numbers; the docs match the code.

### T013: A week on staging
- **Do:** the build on staging, its prices by T006, a gateway and downloads; seven finished days; then Google's total entered.
- **Files:** `docs/guides/staging.md`, `testdata/t013-week.md`.
- **Verify:** criterion 5: under 10%, with the difference explained line by line.

### T014: Acceptance
- **Do:** all criteria in `verification.md`; the user's comparison with Google's page; one PR.
- **Verify:** 11 of 11 pass, and the user accepts the page (criterion 11).
