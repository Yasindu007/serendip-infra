# Tasks: spec 041, Node pools and cluster access

Status: Approved by the user, 2026-12-30, with `plan.md`.

- **[P]** can run beside the task before it. **[A]** can be done by a subagent.
- `contract-guardian` runs before each commit under `core/` or `providers/`.
- Trials use throwaway kind clusters. Staging gets a change only after it passed there.
- Each task's commit closes its issue and is pushed to `spec-041`.

## Foundations

### T001: The trials
- **Do:** try, on throwaway clusters: placement by policy and borrowing; going back under steady requests; whether OpenChoreo keeps a readiness check, spreading and a restart; a shell, a port-forward and long watches through a proxy.
- **Files:** `testdata/trials/`, `testdata/t001-results.md`.
- **Verify:** each has a result with numbers. No request fails while an app goes back. A decision that fails is changed and brought to the user before any building.

**Done as** (2026-12-31): `testdata/t001-results.md`. Through the real gateway, no request failed while an app went back, three times. Decisions 3 and 6 are changed and 12 is new;
the user approved them the same day, with ten requirements that are now in `plan.md` (13 to 16), `spec.md` (criteria 23 to 30) and the tasks below.

### T002: Two ADRs [P] [A]
- **Do:** ADR 0038, placement by admission policy; ADR 0039, cluster access through Serendip.
- **Files:** `docs/decisions/0038-*.md`, `0039-*.md`, `docs/build-vs-adopt.md`.
- **Verify:** `contract-guardian` finds no conflict with the constitution.

**Done as** (2026-12-31): both written, with the user's ten requirements. The third review passed; the first two found that `kubectl` could still have changed the platform's own objects (now refused), that only the
platform pool should ever lend, and two gaps against constitution 5 for the user to decide on before T010 (decided the same day, `spec.md`).

## Pools

### T003: The model and the API
- **Do:** `NodePool` with whether it borrows from the platform pool (off for a named pool until set; nothing else ever lends), a Node's pool, the migration, which pool Serendip recommends at a join and choosing another, changing it with an Approval that lists what moves, and a Component or an Environment asking for a named pool.
- **Files:** `core/resource/`, `core/store/sqlite/`, `core/policy/`, `core/reconcile/approval_nodes.go`, `api/`.
- **Verify:** table tests; an install from the last release comes up with its machines in the right pools; one machine alone has nothing to set; the control-plane and platform pools can't be set to borrow, nothing can be made a lender, and a new named pool doesn't borrow.

**Done as** (2026-12-31): `NodePool` with `borrows` (yes or no), the `movePool` Approval, `spec.pool` on a Node, a Component and an Environment, migration 0032, and `serendip node pool` and
`node move-pool` (the parity test asks for them now; T007 keeps the rest). A store made by the build before this one, with six workers added, came up with all six in the apps pool and nothing written for the control plane's
machine. A move is *executed* but not *verified* until T004 puts the machine in its pool: it sets `status.pool`. The review found two bugs, fixed: approving a join without a pool made a second approval, and saving an app in the console dropped its pool.
Reading a pool is needed to ask for it, so a person with a role on one Project only can't, as for a backup vault.

### T004: Placement
- **Do:** decisions 1 to 3, 13 and 14: labels, taints, both policies, priorities and requests, borrowing or waiting, named pools, what waits and why, and what runs outside its pool.
- **Files:** `core/reconcile/`, `providers/compute/kubernetes/`.
- **Verify:** on kind with 4 nodes, platform pods, apps and builds land in their pools and none of them on a control-plane machine; an app that asks for a named pool runs only there; with the apps machine off they borrow or wait as set; with the policy removed, pods still start.
  A machine joining a named pool has its taint from its first moment. Each lending, taking back and repair of a policy has its entry in the audit log.
  Criteria 23 to 25: each row of decision 13's table with the placement policy working, failing and deleted; a platform service restarted on a machine full of borrowed apps.

**Done as** (2026-12-31). Plan decision 14 has what differs from the plan. Seen on a throwaway kind cluster of four machines (Kubernetes 1.36.4), with stand-in pods in the platform's, builds' and apps' namespaces:
`TestPlacementLive` (each pool, borrowing, waiting, the policy or a class deleted, refusing, a service taking the place of borrowed apps), `TestPlacementReconcilerLive` (lending, taking back, repairs and moves, each with its audit entry; back to one machine),
`TestRelayLive` (an image only the registry has, started on all four). A real K3s agent joined with the join's own flags had the pool's label and taint in its first record. Every chart's pods have requests (`SERENDIP_CHARTS_LIVE=1`).
The contract review found eight bugs of medium weight or more (a moved lender evicted its apps forever, a failed clean-up wasn't tried again), all fixed.
**The second round** (2026-12-31), on the same kind cluster, still with stand-in pods:
- **The relay (RP-391):** `TestRelayLive` now also turns the registry off and replaces every relay. It found a bug: a relay that started meanwhile crashed over and over, so its machine pulled nothing for a while after the registry was back. Now it waits, and all three were ready 7 s after. Who can reach it, what it costs and what stops with it are in RP-391.
- **Replicated storage (RP-390)** is refused in a named pool, with the reason, instead of an app that never starts. Unit tests only.
- **The contract review** found that a machine moved out of a named pool left that pool's app without a place to start again, and that a machine with one copy of several could go into one. Both fixed; its last pass has nothing of medium weight.
- **Tests that failed on a busy PC:** no data race (`-race` clean for placement, the agent and the providers touched), and none came from this task. The same load was run again: 17 console tests failed at their 5 s or 1 s waits, and with longer waits all 1083 passed, the slowest in 9.5 s, most of them the first in their file to load a page's code.
  Two Go tests gave a real network answer 50 ms and 300 ms. The agent's tests now answer without a network, and the others wait longer where the answer is what counts. No assertion was removed.
  Two failures in four more such runs were in the pages, both older than this task. From spec 040: on People, "Show more" pressed within a quarter of a second of the page opening was undone by the search box's timer. Fixed, with a test that failed before.
  And an open terminal began to ask before the tab is closed a moment after it said "Connected"; now at once. The last full run under that load passed everything; the terminal's fix came after it, and was run six times at once and in the whole console suite.

**With the real platform** on the same cluster: ThunderID, OpenBao, OpenChoreo, four apps and a build. All ten checks passed (`verification.md`). Cilium and real K3s machines are T016's, on staging.

### T005: Apps that move without an interruption
- **Do:** decisions 4 and 5.
- **Files:** `core/reconcile/poolreturn.go`, `providers/application/openchoreo/`.
- **Verify:** criterion 19 at 20 requests a second, three times, **zero failed through the gateway**, on kind and then on staging with Cilium; a new copy that never becomes ready leaves the old one serving; a machine that flaps isn't used.
- **Added by the user, 2026-12-31: how long a sudden failure takes.** A study beside the criteria above, which stay as they are.
  - **Measured in T004** (kind, all on the PC's clock): the machine stopped at 0 s; Serendip saw it off after about 62 s and lent the platform's machine after 92 s; the apps' new copies were there after 5 min 17 s; the lending ended within 26 s of the machine's return.
  - **Split the time** between Kubernetes finding the machine dead, the pods' tolerations, eviction, Serendip's passes, scheduling, image pulls and the app becoming ready.
  - **Can it be shorter for apps without files,** with what Kubernetes already has? Weigh cut-off networks, machines wrongly thought dead, two copies running at once, running out of room, split brain, and apps with files.
    No lower eviction time for the whole cluster, and no scheduler of our own.
  - **Keep apart, in words and in numbers:** a planned move; going back after borrowing; a drain; a machine that dies; one copy; several copies; an app with files. A sudden failure isn't called zero-downtime unless it's shown.
  - A change of behaviour that comes out of it goes to the user first.

**Done** (2026-12-31). What's more exact than the plan is under its decision 5. Seen on kind with the gateway and OpenChoreo (`verification.md`): three returns at 20 requests a second with 0 failed, and once with the real ten minutes;
a new copy that never gets ready leaves the old one serving; a machine that failed three times isn't used for an hour; a new version of Serendip restarts nothing.
**On staging** with Cilium: 33 returns, the last 27 in a row with 0 failed, and one machine powered off for real. Two returns lost one request each; staging loses about one in 20,000 without a move too (RP-394).
The contract review found two serious bugs: an app without a check was replaced as if it had one, and a copy that never got ready stayed when somebody had changed the number of copies meanwhile. Both fixed with the rest of its findings, and its second pass is clear.
The study is `testdata/t005-sudden-failure.md`; the user answered its question the same day (`spec.md`, decision 7): T006. Naming a health path has no field in the console yet: T013.

### T006: Two copies, and saying what a failure does
- **Do:** decisions 6, 7 and 12, in the API, Home's list and the alert.
- **Files:** `core/resource/`, `core/topology/`, `providers/application/openchoreo/`, `core/notify/`.
- **Verify:** table tests for the default and for the text; on kind, either machine is drained and no request to a two-copy app fails; a sudden loss is measured.
  Criterion 26: a rolling deploy, one whose copies never become ready, one without room, and two overlapping. Criterion 27: an app that writes down each request's number, killed at each point, every method.
  Also RP-395: a machine that refuses apps by a mark Serendip didn't set isn't room for them.
  **60 seconds on a dead machine** instead of 300, for eligible apps without files (`spec.md`, decision 7): on staging, a machine cut off from the network, how long two copies run at once, and the real recovery times.
  An app that answers 500 by itself isn't left out. The gateway's own configuration is read back: no other retry condition, from us or by default.

**Done** (2027-01-01). What differs from the plan is under its decision 12. Seen on kind and on staging (`verification.md`): two copies drained from either machine with 0 of 1,201 requests failed; criterion 26 with 0 of 2,201; criterion 27 with 1,200 numbers, each seen at most once.
A machine cut off on staging: 8 of 11,200 failed with two copies, 1 min 53 s away with one that chose 60 seconds, 5 min 55 s with the usual wait. RP-395 is closed; RP-396 and RP-397 are new.
The gateway's configuration was read back on staging: `connect-failure` is the only retry condition.
In the API, the CLI, MCP, Home and the machine's alert. The app's page, the form (with `recovery`, RP-396) and the machine's page are T013's.
The contract review found four serious bugs (a background worker got two copies; "starts on another machine" said for the machine with the control plane; apps with files described wrongly once given up; apps from before restarted to spread them). All fixed, with tests.
The staging administrator's password was changed first, and every earlier sign-in ended.

### T007: CLI and MCP [P]
- **Do:** pools, copies and what a failure does, in the CLI and to assistants, who may read and propose.
- **Files:** `api/catalog/`, `cmd/serendip/`.
- **Verify:** the parity test; an assistant can't change a pool without an Approval.
- **Added by the user, 2027-01-01:** T006 is accepted. People can always say one copy for an app that can't run beside itself, and the risk of `recovery: fast` is documented. T006's open checks go to T013, T015 and T016.

**Done** (2027-01-01). T003 and T006 had made most commands. New:
- **One copy from the first moment.** A promotion to production, and a template's new apps, got two copies with no way to say otherwise. Both take `replicas` now. A promotion never changes the number of one that's there.
- **Flags** instead of a whole document: `--replicas`, `--recovery fast|default`, `--pool` and `--borrows`. `node list` shows each machine's pool, `node pool list` what's on, and the failure commands print sentences.
- **Assistants** read pools, copies and failures, and ask for a machine's move; it waits for a person, also for an Owner's assistant (`TestNodePools_AnAssistantOnlyAsks`, `TestNodePoolCommands`).
  Copies, `recovery` and an app's pool are an app's own fields, which they can write under their person's roles, as since spec 021.
- **The risks** are in `docs/cli-and-mcp.md`, the flag's help and the tools' text. New: RP-398, one copy still overlaps for some seconds at a deploy.
- **Staging's cost while off** is its disks (`docs/guides/staging.md`). Nothing was started for it.

## The three-member layout

### T008: Promoting workers
- **Do:** decision 8: the planner proposes it for workers that already joined (closes RP-198), and what to do with a worker that holds a volume.
- **Files:** `core/topology/`, `core/reconcile/topology.go`.
- **Verify:** on a throwaway cluster of 4, one Approval gives three members; a step made to fail stops the plan, says the state, and it can go on.

**Done** (2027-01-01). What's more exact than the plan is under its decision 8. Seen on four real K3s machines on Google Cloud (`verification.md`): one Approval gave three members in 5 min 8 s, with 0 requests and 0 API checks failed; a promotion made to fail stopped with its state, and the next plan finished it;
the recovery from a lost majority works as written. The datastore's snapshot is new in the agent, for clusters that are replicated already.
Found on the way and fixed: a member was demoted, or a worker promoted, without looking for a volume no pod uses, whose files would have been deleted; apps were reported as running on machines they can't start on.
The contract review went three rounds: it found that a plan that failed early forgot the machine left halfway, and that removing that machine could fail for good. Fixed, each with a test.
RP-198 is closed. New: RP-399 (two members for some minutes), RP-400 (the backup stays on the primary's disk), RP-401 (the planner's reads). *Recreate* is studied in RP-398, and the consent question is in T010's investigation.

### T009: Moving the platform services
- **Do:** decision 9, with its two Approvals.
- **Files:** `core/reconcile/`, `providers/identity/`, `providers/secrets/`, `providers/observability/`, `providers/build/`, `providers/application/`.
- **Verify:** people, secret values, apps and images are the same before and after; each interruption is measured; a copy that fails leaves the service where it was; nothing moves, and no old volume goes, without its Approval.

**Done** (2027-01-01), on the real platform. One Approval moves Secrets, sign-in, the image registry and the observability stores to the platform pool, one at a time, each away for 12 to 43 s. Everything was the same afterwards. A second Approval deletes the old files. Results: `verification.md`.
- **This isn't high availability:** each service still has one copy. All go to one machine, so that one more machine and no more than one can stop them (RP-402). `serendip availability` and the Nodes page now list what stops with each machine.
- **Needs platform backups** and a confirmed recovery kit first; until then the pool's page says so.
- **If it's interrupted,** it's finished or taken back from what the cluster shows, before OpenBao or ThunderID are set up, so neither can start empty. In the one case where nobody saw whether the service served, both sets of files are kept and a person decides (`operations.md`).
- **Replicated storage works in a named pool** (RP-390), on an install from now on; an older one is refused there until its setting is in use.
- **Priority and room:** every platform service has requests and the platform's priority already. Cilium's and the local storage's parts have none (RP-404).
- New: RP-402 to RP-405.


## Cluster access

### T010: The proxy
- **The investigation is done and its rules approved** by the user, 2027-01-01: `testdata/t010-findings.md`, `spec.md` decisions 13 to 17, ADR 0040.
- **The investigation:** what an Owner's rights allow, tried on a throwaway cluster, not assumed: making and changing service accounts; their tokens; roles, cluster roles and bindings; certificates; privileged containers, `hostPath`, the host's network and
  namespaces; a workload that uses a privileged service account already there; the API from inside a workload; any other way to more rights or lasting access. Reported: a comparison with AKS; each way, with evidence; which are prevented already; which this spec can
  close simply; which need spec 039; the rules and acceptance tests proposed; what it costs administration and workload identities; decisions for the user.
  **Added by the user, 2027-01-01:** whether an assistant may turn on `recovery: fast` only with the owner's explicit consent, and how the server would enforce that. Today the tools' text asks for it and nothing checks: a role that may change a Component may set it (RP-396).
- **Do:** decisions 10, 18 and 19, with the entries in Activity.
- **Files:** `api/cluster_access.go`, `core/reconcile/`, `providers/compute/kubernetes/`, `core/policy/`.
- **Verify:** criteria 12 to 16 and 30, on kind; a test for each refusal, with scaling to zero tried by scale, patch, apply and edit, and writes to each kind without a namespace (a `NoExecute` taint too) and to the platform's namespaces; no write when the record can't be made; reading only while protection is on `report`; a blocked person's open watch ends in the time written down.
  And criteria 31 to 35: each way of the findings, through Serendip **and** straight at the API server as the person; apps, builds, backups and workload identities go on.

**Done** (2027-01-02), on kind with the real `kubectl` and on a whole install on Google Cloud. Results, and which were tried where: `verification.md`. What a person sees: `docs/guides/kubectl.md`.
- **One table** makes Serendip's check and Kubernetes' roles; admission rules see the object whichever way it's written. Each holds without the others, but for reading (RP-407).
- **Settings, Protection** says whether the cluster limits `kubectl` and which namespaces are without the pod rules.
- **An assistant's `recovery: fast`** is the `fastRecovery` Approval. A person who may change the app sets it directly, as before.
- **Trying it found** that Serendip's volume backups wouldn't have passed *baseline*. Fixed.
- New: RP-406 to RP-410. RP-387 and S14 stay open for spec 039.

### T011: `serendip kubeconfig`
- **Do:** the command and the credential helper, on Windows, macOS and Linux.
- **Files:** `cmd/serendip/`.
- **Verify:** criterion 11 on the user's PC against staging; an existing kubeconfig keeps its other contexts; no token is in the file.

## The console

### T012: The mockup
- **Do:** a clickable mockup of the Nodes page, the pool of a machine, two copies, and the failure texts, with the three kinds of availability apart (decision 15).
- **Files:** `mockup.html`.
- **Verify:** the user accepts it. T013 waits for that.

### T013: The pages
- **Do:** what the mockup shows, and *Connect with kubectl*. Also a field for an app's health path, which only the API has (T005), and for `recovery: fast` with what it risks (T006, RP-396), and the failure texts on the app's page, its form and the machine's page: without a path or an open port an app can't go back by itself.
  And how many copies, where an app is made, promoted or made from a template (T007: the API and the CLI take `replicas`), with what one copy doesn't promise (RP-398).
- **Files:** `ui/src/screens/`.
- **Verify:** the console's checks, and the pages in a browser against a real cluster.
- **From T006, not verified yet:** Home's line in a browser while a machine is off.

## Closing

### T014: Cost and docs [A]
- **Do:** idle memory and CPU of one machine before and after; the docs the spec names; the risks.
- **Files:** `docs/`.
- **Verify:** criterion 10 with numbers; the docs match the code; criterion 29 by a search of every page, alert, CLI text and document for "HA" and "available".

### T015: Staging
- **Do:** a fresh backup; the seven machines into their pools; three members; the services on machine 4; machines 2 and 3 tried at 4 GB; the script and the scaling by use with the new least of three machines.
- **Files:** `scripts/staging.sh`, `scripts/staging-idle.py`, `docs/guides/staging.md`.
- **Verify:** criteria 1 to 9, 19, 20, 23 to 28 on staging with Cilium, the gateway's times decided from them, and each state in the spec's table.
- **From T005:** why one connection in 20,000 to the gateway hangs (RP-394), with a caller on another machine; and the gateway's pod, which an update from before pools leaves on an apps machine without its priority until it next starts.
- **From T006, not verified yet:** staging ran a build from just before T006's commit, without the table of `serendip failures`. Repeat with the final build: two copies by default, a machine cut off with and without `recovery: fast`, and the gateway's retries read back (`connect-failure` only).
  The machine alert's text in a real message. A failure's text for the machine with the gateway, and with three control-plane members.

### T016: Acceptance
- **Do:** all criteria in `verification.md`; the user's walk; one PR.
- **Also from T004,** on staging: placement, borrowing, a build pulled on another machine and the policies' repair, with Cilium and real K3s machines that join with their agents, and a machine lost for real (`verification.md`, "Not seen yet").
- **Also from T008** (the user, 2027-01-01): how long the Kubernetes API is away during the first conversion of the datastore, with a probe that's seen to work first: it has to show a stop that's made on purpose.
- **Also from T010** (`verification.md`, "Not seen yet"): `kubectl` through the real gateway; every namespace of staging and the L480 (`room` too) checked before the pod rules; an assistant's `recovery: fast` with a real sign-in.
- **Also from T009:** the last changes for Longhorn in named pools (an older install's setting, and its machines not counted until it's in use) are in unit tests only.
- **Before it closes:** every item of `verification.md`, "Not seen yet", is seen, or the user has accepted that it isn't.
- **Verify:** 35 of 35 pass, and the user accepts the pages.
