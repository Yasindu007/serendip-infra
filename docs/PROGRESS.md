# Progress / session state

**Read this file first in every new session**, before touching code or
docs. It's the single source of truth for what's done, what's in
flight and what's next. It's overwritten each session, not appended to.
Keep it short: per-task notes go in the open spec's `tasks.md` ("Done
as") and `verification.md`. When a spec closes, its notes here shrink to
one line. Git history has the detail if you need archaeology.

Companion docs: `docs/PRD.md` (why/what/roadmap, changes rarely),
`docs/constitution.md` (non-negotiable rules, changes almost never),
`docs/risk-register.md` (known risks, performance costs and trade-offs,
with when to revisit each), `docs/build-vs-adopt.md` (what Serendip
builds, adopts or rejected, and why), `docs/roadmap-after-ga.md` (the
ordered plan after v1 GA).

Last updated: 2027-01-02 (spec 041 T010 done)

## Current phase

**Spec 035, Hardening and console gaps, merged** (PR #700, `5d7e6d0c`, 2026-12-29, by `serendipinfra` with a merge commit; epic #76 and all 55 task
issues closed). 39 of 39 criteria PASS, the ten journeys accepted by the user. Detail: `specs/035-hardening-and-console-gaps/tasks.md`
and `verification.md`. ADR 0035, ADR 0036; RP-340 to RP-367; migrations 0021 to 0027. Cleaned up: its copies in `~/.serendip-t018` are deleted.
- **Spec 040, People and sign-in, merged** (PR #741, `59f09580`, 2026-12-30, by `serendipinfra` with a merge commit; epic #704 and its 19 tasks closed): 22 of 22 criteria PASS, the pages accepted, the security review with nothing to fix (`verification.md`). ADR 0037; RP-368 to RP-386;
  migrations 0028 to 0031.
- **T004 of spec 041, placement, is done** on branch `spec-041` (#728): ten of ten checks with the real platform on a throwaway kind cluster (`specs/041-node-pools-and-cluster-access/verification.md`). Not seen yet: Cilium and real K3s machines (T016).
- **T005, moving without an interruption, is done** (#729): on kind and on staging with Cilium, the last 27 returns there in a row with 0 failed, and one machine powered off for real (away 5 min 50 s). New: RP-393 (most machines off: nothing moves), RP-394 (about one connection in 20,000 to staging's gateway hangs, for T015), RP-395 (a marked machine counts as room; closed by T006).
- **Staging** runs T006's code (`preview-20261231-03a00df-dirty`, built just before its commit; without the table of `serendip failures`) and is off; the store from before is in `/var/lib/serendip.before-…` there, and backup `platform-20261231-090940` is older. stage-2 is back in the apps pool.
- **Decided by the user, 2026-12-31** (`spec.md` of 041, decisions 7 to 12): 60 s instead of 300 s on a dead machine for eligible apps without files, else by the owner's choice; RP-393 in spec 043's alerts; RP-395 with T006; RP-394 stays with T015; the health path's field with T013;
  staging's admin password was changed on 2027-01-01 (it's in the same file), and no secret goes to a session's log.
- **T006, two copies and what a failure does, is done** (#730): two copies by default for a production app that's open to the outside; the gateway goes around a dead copy and never sends a request twice; `recovery: fast` on a Component is the owner's choice of 60 s (RP-396: it runs twice while its machine is cut off).
  On staging with a machine cut off: 8 of 11,200 requests lost with two copies, 1 min 53 s away with `fast`, 5 min 55 s without.
- **T006 is accepted by the user** (2027-01-01): `recovery: fast` stays the owner's choice, background apps stay at one copy, the gateway's retries stay as they are, RP-396 and RP-397 stay tracked. Its open checks are in T013, T015 and T016, **not verified yet**.
- **T007, CLI and MCP, is done** (#731), in tests only, without a cluster: `replicas` on a promotion and a template, so an app that can't run beside itself never starts with two; flags for pools, copies and recovery; an assistant only asks for a machine's move. RP-398: one copy still overlaps for some seconds at a deploy.
- **T007 is accepted by the user** (2027-01-01).
- **T008, promoting workers, is done** (#732): one Approval takes joined workers to three control-plane members, on four real machines with no failed request; a stopped plan is followed by one that goes on from there. **It makes Kubernetes' control plane survive one machine, not the platform:** Serendip, sign-in, secrets and the gateway have one copy each.
  RP-398 stays tracked, with a study of an optional *Recreate*: build it only for an app that needs it.
- **Staging's disks stay as they are** (the user, 2027-01-01): about $57 is accepted. Don't delete or move them. They use all of the trial's disk room in Singapore, so throwaway machines go to another region (T008 used `asia-south1`, scripts in `D:\t041\t008`).
- **T008 is accepted by the user** (2027-01-01): RP-398 (*Recreate*) waits for a real app that needs it; RP-399's window with two members is accepted, named in the Approval, and studied; T016 measures the API's time away in the first conversion; the Windows CLI bug stays #743.
- **T009, moving the platform services, is done** (#733), on real machines: one Approval moves them, each away 12 to 43 s, with everything the same afterwards, also with `serendipd` killed in the middle. A second Approval deletes the old files. Still one copy of each (RP-402). Replicated storage works in named pools on new installs (RP-390).
- **T009 is accepted by the user** (2027-01-01). Its checks that are in unit tests only went to T016.
- **T010, `kubectl` through Serendip, is done** (#734): a list (ADR 0040), checked by Serendip, by Kubernetes' roles and by admission; *baseline* pod rules everywhere but the platform; the `fastRecovery` Approval for an assistant. Tried on kind with `kubectl` and on a whole install. New: RP-406 to RP-410. RP-387 and S14 stay open and block GA (spec 039).
  Not seen: the real gateway, staging and the L480 (T016). **An update to this version puts the pod rules on every namespace that passes,** `room` on the L480 included; one that doesn't pass is left and named.
- **NOW: T011,** `serendip kubeconfig`: the command and the credential helper, which sends the password proof to `POST /v1/clusteraccess/confirm`. Order: 041, 042, 039; 043 beside them.
- **T004's test is cleaned up:** the test `serendipd`, the kind cluster `t041-place` and `D:\t041\t004` with its admin key are gone.
- **Default alerts for placement, backups and certificates:** approved by the user 2026-12-31 as a separate small change, spec 043 (`specs/043-default-alerts/spec.md`, a draft with their ten requirements). Next there: its defaults and open questions, for the user's yes. It must not delay T005.
- **RP-041** (anyone in the cluster can push to the image registry) **blocks GA** (the user, 2026-12-31): a small spec of its own, not written yet, for deploy by digest, then sign-in and TLS for pushes. Not part of T005; its second part goes well with T009.
  T001 to T003 are done: the trials, ADR 0038 and 0039 with the user's ten requirements (plan decisions 13 to 16, criteria 23 to 30), and the pools' model and API. Answered by the user 2026-12-31 (`spec.md`, "Decided by the user, 2026-12-31"): the narrower `kubectl` rights and the shell are accepted; the credential and workload bypass isn't. **Before T010:** the investigation in `tasks.md` goes to the user, who approves its rules. It doesn't block T004 to T009. Order: 041, then 042 (its plan is drafted on branch `spec-042`, not approved yet), then 039. Then platform updates (no spec yet, before GA), the code clean-up,
  and spec 039. The order of the last ones is a suggestion the user has seen.
- **Small, not started:** the GitHub job "Label external contributions" fails to start on every pull request, since spec 035 at least.
- **Staging** (2026-12-30): `https://stage.serendipinfra.com`, guide in `docs/guides/staging.md`; local files (SSH config, `admin`'s password) in `D:\t040\stage`. **Delete it by 2027-03-05**
  (`scripts/staging.sh delete --yes`), and revoke the Cloudflare token `serendip-stage-dns`.
- **T019 done** (#723). Two wishes from the walk stay open: narrower roles (`docs/PRD.md`, proposed specs), and a new password that may equal the old one (RP-383).
- **Spec 041, node pools and cluster access:** `spec.md`, `plan.md` and `tasks.md` (16 tasks, epic #724, #725 to #740) approved by the user 2026-12-30, with changes 2026-12-31.
  On branch `spec-041`. Its mockup (T012) needs the user's yes before the pages.
- **Staging has seven machines** and scales by use: `scripts/staging.sh scale 7`, and `docs/guides/staging.md`. The stop of the workers after an hour and the
  19:00 stop were seen working; stage-1's stop after four hours wasn't. $293.09 of the trial's $300 was left on 2026-12-30; it ends about 2027-03-07.
- **Staging has buttons** (start, start all seven, stop, status) in the private repository `Yasindu007/serendip-stage-button`; the 09:00 start is gone.
- **Spec 042, what cloud machines cost:** `spec.md` approved by the user 2026-12-30, to be built beside 041. Next: its `plan.md` and `tasks.md`, for approval.
- **Accepted by the user, 2026-12-30:** People, Groups and Your account.
- **After 035, before 039** (the user, 2026-12-28): a new spec "People and sign-in": Google and GitHub for people already added, People and
  Groups pages, passkeys (RP-362, RP-367), private access to ThunderID's console, privacy and terms links, S12; tried on a private staging cluster in
  Google Cloud with a real domain. Then 039 (pre-GA tightening, epic #643, `docs/hardening-backlog.md`).
- **Roadmap additions** (the user, 2026-12-28) are in `docs/roadmap-after-ga.md`: platform updates before GA, "Make permanent" with the Terraform
  provider, items 8 to 13, and what opening serendipinfra.com needs.
- **Asked, not to build now:** separate clusters for dev and prod. OpenChoreo's Environment names its DataPlane (`dataPlaneRef`), but Serendip
  points every one at `default`.
- **Not tried live:** *Ask AI* and *Roll back* from a Logs answer (T045).
- **The dev server** (`scripts/dev-up.ps1 -Restart -BuildUI`, `:8088`) runs `6800fd55`, all of 035 but a text on the Secrets page. Projects there: the user's (`my-journey` was for the walk).
- **Seeing a build without a new server:** `testdata/pages.mjs --dist=` opens every page of the dev server with the built console;
  `testdata/t034-secrets.mjs` and `t011-first-app.mjs` go through the forms and delete what they made.

**Spec 034, HTTPS, merged** (PR #645, `ca62bc3`, 2026-12-26, by
`serendipinfra` with a merge commit; epic #75 and all 22 task issues
#621–#642 closed). `specs/034-https/verification.md` has every criterion
PASS and "T022's reviews".
- **What it built:** one HTTPS setting at `/` (own domain, sslip.io address
  name or `localhost`; internal CA, ACME DNS-01 or an upload), the
  Certificates capability on cert-manager, the HTTPS reconciler, the
  gateway's 443 with the console passed through to `serendipd`'s own TLS
  listener, sign-in at `https://identity.D`, the agent channel over TLS
  (pinned key, joined agents move, then plain HTTP closes), CLI trust by
  fingerprint, the wizard's page, the certificates in the platform backup.
  ADR 0034; RP-301 to RP-339.
- **Decided at the close (the user confirmed, 2026-12-26):** changing the
  domain and certificates is an Owner's at `/`, an Owner's assistant
  through MCP included; a Contributor keeps the check; removal stays a
  person's (plan decision 13 "As built in T022"). A person-only rule was
  tried and dropped: MCP's `https_set` and `certificate_import` would only
  ever answer 403. Accepted: RP-337 (no name constraints on the internal
  CA; hardening S13, for 039), RP-338, RP-339.
- **A test race fixed outside the spec:** PR #646 (`d5180b6`), the OpenBao
  test fake's events read under its lock; it had failed CI's `-race` on
  main (2026-12-24) and on PR #645.
- **Cleaned up after the merge (2026-12-26):** `serendip-t034` deleted, the
  hosts line removed (by the user), `serendip-t018` started and the dev
  `serendipd` running the merged build on `:8088` (`scripts/dev-up.ps1
  -BuildUI`). Its store `~\.serendip-t018\t023.db` migrated forward; the copy
  from before is in `~\.serendip-t018\before-spec034` (older ones beside
  it). `dev-up.ps1` under Windows PowerShell 5.1 can stop at its first
  API-server probe while the node starts: run it again.
- **The L480's admin password** (it reached a chat in spec 034's T019) can change once the L480 runs spec 040 (hardening S12, closed): on *Your account*. Measure idle there then too (criterion 20 was measured on kind).
- **Epic bodies** go through a checked file, never a pipe (spec 034's in
  `D:\t034\gh\`, with `close_task.sh`).

**Spec 036 merged** (PR #550, `8aa3ef4`, 2026-12-14, by `serendipinfra`
with a merge commit; epic #382 and all 16 task issues closed). Specs 031
small-3 (PR #531) and 037 (PR #532) merged on 2026-12-12. F7 (promoting
a joined worker) is left to the **Node pools** spec, a proposed spec in
the PRD, its place in the order undecided.

**Spec 038 merged** (PR #598, `76124f4`, 2026-12-22, by `serendipinfra` with
a merge commit; epic #576 and all 21 task issues closed).

**Spec 033 merged** (PR #620, `c2c2bed`, 2026-12-24, by `serendipinfra` with a merge commit; epic #74,
tasks #599–#619, branch `spec-033`). `specs/033-setup-wizard/verification.md`
has every criterion PASS; epic #74 and all 21 task issues closed. What it built: a new store
waits for setup behind a one-time code (`<store>.setup-code`), the wizard in
the console, `serendip setup …` and the API (`/v1/setup*`), the catalogue in
the provider registry, the first administrator's name and password chosen at
setup, a restore through the wizard (`serendipd` exits 75 once the store is in
place, systemd starts it paused), and Part 0: `install.sh` and unversioned
preview releases (`preview-YYYYMMDD-<sha7>`, the first published:
`preview-20261223-61bb0ff`). ADR 0033 (with Amendment 1: the confirm's
password write is a bounded exception to constitution 3), RP-288 to RP-300.
On Windows the wizard's restore can't move the store into place (RP-292;
`serendipd` is Linux only): the T021 kind run was finished by `serendipd
restore`, and a Google Cloud VM did the whole restore by the CLI. A backup
can be restored once: the restore takes the vault's mark. Tools kept: the
clean worktree for releases is `D:/t033/wt` (the script refuses a dirty
tree); `GOCACHE=D:\t033\gocache`, `GOTMPDIR=D:\t033\gotmp`; GCP is
`D:\t032\env.sh` and `t017-tunnel.sh` (IAP), no VM is running; Garage
(`D:\t038\garage`) is removed; GitHub task closes go through
`D:\t033\gh\close_task.sh <issue> "<msg>"`.

**Flaky CLI test on Windows:** `TestConcurrentRefreshHappensOnce` fails now and then in a full run ("credentials.lock: Access is denied": Windows answers that while the lock file is being deleted, and `lockCredentials` only waits on "exists"). It can also hit a person. Issue #743.

**Flaky console tests:** under a full `vitest run` here one jsdom test fails
per run, a different one each time (`platformbackup`, `costs`); each passes
alone. Not yet an issue.

Bug #572 is merged (PR #575). Bug #573 stays open.

The dev build and the L480 don't have T019's fix to cost insights (RP-152),
which has unit tests only. The cloud bed's scripts are in `D:\t017`
(`deploy.sh`, `tunnels` from `D:\t015\vm`, `bed.sh`, `join-all.sh`,
`live.sh`; gcloud needs `D:\t032\env.sh`: IPv4 only).

- The dev `serendipd` (spec 038's T010 build) is **stopped**: stopped
  2026-12-26 with the user's OK so the L480's wizard could use the
  desktop's port 8088 (it was PID 44060, logging errors while
  `serendip-t018` is stopped). Start it with `scripts/dev-up.ps1` once
  `serendip-t018` runs again (after T022). Its store
  is at migration 0016 (a copy from before is in
  `~\.serendip-t018\before-0016`). If `scripts/dev-up.ps1` fails right after the kind container
  started, run it again: it stops if the API server doesn't answer yet.
  Its startup sweep removed
  the leftover assignment `01a26fe3…` (Approval `01a28c0e…`). The live
  check (Project t549, cascade) is in `D:\t549`. The CLI in
  `~\.serendip-t018\bin` is old; T012's, signed in, is
  `D:\t012\serendip3.exe`.
- `serendip-t018` is its spec-029 state, plus spec 036's OpenBao
  (Kubernetes auth, TLS) and the `secretfiles` package (refresh 2m).
  The workload audit is off. No spec 036 bed is left. The newest CLI is
  `D:\t036\t009\serendip-new.exe` (spec 036's).
- **Epic bodies** are edited through a checked file on D:, never a pipe
  into `gh issue edit` (epic #382 was blanked for 2 minutes on
  2026-12-13 and restored from GraphQL `userContentEdits`).

**After GA** (the user, 2026-12-13, after a review of floci-az):
`docs/roadmap-after-ga.md` and the PRD's "After v1 GA" section give the
order:
1. Terraform/OpenTofu provider
2. on-demand packages
3. PostgreSQL
4. object storage (S3)
5. cache and messaging
6. Azure Policy, ported from floci-az
7. optional floci-az dev/test package

Apps use standard drivers, not the Azure SDKs. There's no ARM
compatibility.

Test-bed notes (T028): a webhook receiver (`python -I
D:/t028/hook/recv.py D:/t028/evidence/webhook.log`, port 8765) for the
`t028-node-health` rule and the `t028-webhook` channel; `D:\t028\mcp_call.py`
calls MCP tools; `D:\t028\update*.sh` are the sudo scripts used. The two
VirtualBox VMs (`serendip-vm1-amd` `.12`, `serendip-vm2-intel` `.31`,
DHCP reservations) froze twice (Hyper-V underneath).

`gh`'s active account is serendipinfra: switch to Yasindu007 only to
open a PR (`gh auth switch -u Yasindu007`), then back.

- **Test beds:** Google Cloud trial, project `serendip-test-517008`
  (account `serendipinfra@gmail.com`, $10 budget alert excluding
  credits; never upgrade; delete VMs after each use; nothing is running
  now). Call gcloud by its full path
  (`/c/Users/malit/AppData/Local/Google/Cloud SDK/google-cloud-sdk/bin/gcloud`).
  Outbound port 22 may be blocked where the user is: reach VMs through
  `gcloud compute start-iap-tunnel <vm> 22 --local-host-port=localhost:222N`
  and plain `ssh -p 222N`; never `gcloud compute ssh` (it offered to
  overwrite `~/.ssh/id_ed25519`). The user will buy 2+ real nodes for the
  final run with the L480 (T028); desktop/Zenbook VMs are the fallback.
  Oracle: no Arm capacity, abandoned.
- **L480 state (2026-12-28, wiped and restored in spec 035's T038):** `preview-20261228-b167eaa` by `install.sh`, the store restored
  from a platform backup: default providers, the packages `openchoreo-observability-plane`, `openchoreo-tracing`,
  `openchoreo-workflow-plane`, `secretfiles`; HTTPS on `192-168-1-22.sslip.io` with the same internal CA (root SHA-256
  `80746411…3772e9ff`, trusted in the desktop's user store); protection enforcing; administrator `admin`, same password (the
  Secret `serendip-identity/serendip-identity-admin`, `D:\t034\t019\work-install\admin-password.txt`). No Projects, no
  backup, no agent channel. The stores from before the wipe are deleted (2026-12-28);
  older ones are in `~/old-serendip-*`. `~/.kube/config` is K3s's own administrator, not Serendip.
- **Kind state:** the currency is EUR, with no expenses or budgets.
- **Drive D: is 93% full** (3.7 GB free on 2026-12-25; a full `go test`
  filled it and failed). `D:\t033\gocache` holds 8.2 GB of build cache.
  Run tests with Go's default cache on C: (unset `GOCACHE`/`GOTMPDIR`; C:
  had 18 GB free on 2027-01-01).
- **Drive D: went RAW on 2026-12-05** (fsync and in-page I/O errors),
  and came back after a restart. If it happens again, stop writing to D:
  at once and copy work to C:. Consider checking the drive's health.

**Bug #549:** merged 2026-12-19 (PR #551, `5bf90d7`); RP-235, RP-236.
The L480 has the startup sweep since T018.

**Planned order** (the user, 2026-11-24/28): 031 small-3
(#72), 036 Workload identity (#382), 032 Storage (#73), 038 Serendip's own
backup (#576), **033 Setup wizard (#74)**, 034 HTTPS (#75), 035 Hardening and console gaps (#76),
then **039 Pre-GA tightening (#643)** (the user, 2026-12-24: a separate spec
after 035; its list is `docs/hardening-backlog.md`).
Spec 036 runs after 031 but keeps the next free number, so the other
epics keep theirs.

**Fixes outside a spec, merged 2026-12-06:** PR #481 (Serendip's logo on
ThunderID's sign-in page; the L480 gets it once it runs a build from
`main`) and PR #482 (stale status text, the CodeRabbit hook's path; the
CodeRabbit CLI is signed out: the user can run `wsl` then `coderabbit
auth login`).

## Done specs (one line each; detail in `specs/NNN-*/verification.md`)

- **038 Serendip's own backup** (#576): PR #598 merged 2026-12-22 by
  `serendipinfra` (`76124f4`, merge commit). Criteria 1–18 PASS (kind, K3s on
  Google Cloud, the L480; 14 by API tests). ADR 0032 (the restore on the
  machine until 033); RP-271 to RP-287. On the L480: a 51 s backup, a 9.9 s
  stop of sign-in and Secrets, +1.5 MiB idle.
- **032 Storage for apps** (#73): PR #574 merged 2026-12-20 by `serendipinfra`
  (`868a210`, merge commit). Criteria 1–21 PASS (kind, the L480, Google Cloud). ADR 0031 (restic in our own Jobs); RP-237
  to RP-270. Longhorn missed its idle marks and stays as an optional package,
  off by default (the user's decision, RP-241).
- **036 Workload identity** (#382): PR #550 merged 2026-12-14 by
  `serendipinfra` (`8aa3ef4`, merge commit). Criteria 1–16 PASS (kind,
  the L480 for 4 and 12–16, K3s + Cilium in a container for T012).
  ADR 0030; RP-199 to RP-234. Beyond the plan: an access log per Secret,
  every OpenBao caller audited when on, the file refresh bound is the
  interval plus ~90 s (T016). The L480 runs its build.
- **037 Disable the bundled Traefik** (#516): PR #532 merged
  2026-12-12 by `serendipinfra` (`6905506`, merge commit). Criteria 1–13 PASS (Google Cloud in both orders and on three
  members; the L480 migrated in 40 s). Amendment 1 (re-propose after a
  failure; the preview names servers and counts). RP-193, RP-194.
- **031 small-3, more nodes joining** (#72): PR #531 merged 2026-12-12
  by `serendipinfra` (`3e72b6f`, merge commit). Criteria 1–29 PASS (live
  on Google Cloud and the L480 with two VMs; 12, 13, 24 by unit tests).
  ADR 0029; RP-170 to RP-192, RP-196 to RP-198. Decisions beyond the
  plan: env vars for the agent channel; heartbeats in memory, written on
  change or every 5 min; an AI agent may hold Node Onboarding.
- **030 Cost and delivery insights** (#71): PR #483 merged 2026-12-07 by
  `serendipinfra` (`db3ec40`, merge commit). Criteria 1–36 PASS (13 by
  unit tests only: no Component can declare a volume in v1). ADR 0028;
  RP-149 to RP-169. **Optimise later:** RP-165 (sample CPU 73 ms on the
  L480) and RP-166 (idle +4.9 MiB). CI caught a console crash on
  malformed answers, fixed with `apiDocument` (`ui/src/api/client.ts`).
- **029 AI diagnosis** (#70): PR #452 merged 2026-12-05 by
  `serendipinfra` (`6c7d8ea`, merge commit). Criteria 1–20 PASS.
  RP-147 and RP-148 accepted (RP-148: +1.4 MiB idle). ADR 0027.
  Open for later (not v1): mapping the autonomy matrix's SEV1–SEV4 to
  the built severities ("Autonomy beyond Review").
- **028 Incidents** (#69): PR #425, `a7e6462`, 2026-11-29.
- **027 Templates and a scaffolder** (#68), **026 Secrets into
  Components** (#67, PR #381), **025 Networking** (#66, PR #368), **024
  Alert rules and notification channels** (#65): merged.
- **001–023:** merged; every epic is DONE with its checklist and
  `verification.md`.

## The L480 (the first real node, since 2026-11-28)

- **Hardware:** ThinkPad L480, i5-8250U (4c/8t), 7.5 GiB usable (two
  SO-DIMM slots, so 16 GB is one stick away), 128 GB NVMe. Ethernet runs
  at 100 Mb/s only (the cable or the port). Battery charge limit 75–80%.
- **OS:** Ubuntu Server 24.04.5 at **192.168.1.22** (a DHCP reservation).
- **Reach it as `serendip-l480`** (Tailscale, 100.80.135.53; since
  2026-12-06), from home or the office. No router port is forwarded.
  SSH is key only (`/etc/ssh/sshd_config.d/10-no-passwords.conf`).
  `192.168.1.22` works only at home.
  User `serendip`, key login from the desktop's `~/.ssh/id_ed25519`. Lid
  and sleep disabled, 4 GB swap. `sudo` needs the user's password, so
  **the user runs every root step**.
- **K3s** v1.36.4+k3s1 with Cilium 1.20.5, installed by `install.sh`
  (`serendip-agent bootstrap --cni cilium`) on 2026-12-28. Kubeconfig:
  `KUBECONFIG=~/.kube/config` (K3s's own administrator).
- **`serendipd`:** install.sh's layout since 2026-12-26: the service
  `serendipd.service` as `serendip`, the binaries in `/usr/local/bin`, the
  store and OpenBao's keys in `/var/lib/serendip`, settings in
  `/etc/serendip/serendipd.env`. The plain console on 127.0.0.1:8088, the
  TLS one on `:8443` behind the gateway's passthrough. Logs: `journalctl
  -u serendipd`. See "L480 state" above.
- **On it:** nothing but the platform and the four packages (no Projects
  or apps; the AI connection isn't set up).
- **From the desktop:** **https://192-168-1-22.sslip.io/** at home (the
  desktop trusts its CA), sign in as `admin`. Elsewhere, over Tailscale:
  `ssh -N -L 8088:127.0.0.1:8088 serendip@serendip-l480`, then
  http://localhost:8088 (the desktop's dev `serendipd` holds 8088 when it
  runs).
- **Measured costs:** RP-089 and the footprint doc
  (`profiles/edge-1/bench/results/2026-11-29-l480-packages/`).
- **Anytime (the user):** a better Ethernet cable, optionally a second
  8 GB stick, and a check that the battery limit survives a reboot.

## Test beds (desktop)

- **`serendip-t018`** (kind, kindnet): the main dev cluster, kubectl
  default context `kind-serendip-t018` (the repo's kube-context guard
  reads it). The spec 029 state is left on it: seed Project t029 (deleted since), INC-7
  resolved, extra role assignments on t029. CPU requests are near full,
  so a rolling update's surge pod can stay Pending. Start it with `docker
  start serendip-t018-control-plane`.
- `serendip-t025` and `t025` are stopped (`docker start
  <name>-control-plane`).
- `kind load` fails here: use docker save + ctr import into the node.
- **Orphan platform objects** (a Component or Project gone from the store
  but still running): on kind, test debris, deleted. 2026-12-05: spec 014's
  projects `app-2c9fee5557` and `app-b591c724ce` (4 Components, 5 pods),
  found by the cost sampler as unattributed. If it happens on the L480 or
  right after a delete through Serendip, treat it as a possible clean-up
  bug instead.
- The CLI needs `serendip login` again after Thunder restarts.
- **The user does these** (the permission classifier refuses them):
  starting Docker Desktop, editing `.claude/settings*.json`, and
  `dev-up.ps1 -Restart` (the user types `!` first, with no space).
- **Disk:** D: is nearly full now (see above); C: has room. Use Go's
  default cache on C:.

## GitHub

- Org repo `Serendip-Infra/serendip-infra` (remote `upstream`); fork
  `Yasindu007/serendip-infra` (remote `origin`). The fork's `main` is
  stale and not used. Branch from `upstream/main`.
- `gh` has two accounts. **`serendipinfra` is active**: it merges PRs,
  writes issues and epics. Open a spec PR as Yasindu007 (`gh auth switch -u
  Yasindu007`, then switch back), with `--no-maintainer-edit` (the fork's
  collaborator grant is refused).
- The token lacks the `project` and `workflow` scopes. Add them with `gh
  auth refresh -h github.com -s project,workflow` only when they're
  needed. If pasting a PAT fails, use the browser device flow.
- **Deferred cleanup (the user, 2026-11-16, "later but keep in mind"):**
  #283 duplicates #284 and should be closed. About 245 backfilled task
  issues lack an assignee and a milestone, and 59 have overlong titles.
  The fix is one paced PATCH per task, about 13 h, as a background run.

## Open, not scheduled

- **On hold since 2026-10-20:** RP-014 (a Secret write can answer 409
  after writing), RP-015 (show an agent's sponsor by name), RP-017 (an
  opaque paging cursor); approval retention (RP-003); approval policies
  for people (RP-007); other destructive verbs once the API has them; a
  real T470 run (RP-008).
- **Hardware tiers:** how low/medium/high/custom installs fit with the
  topology profiles (`deployment-profiles.md`, open questions).
- **Serendip's own logging** (the user, 2026-12-07: "will look into
  logging separately"): `serendipd` runs on the host, so its logs reach
  journald only, never OpenObserve; heartbeats leave no log line
  (RP-178). Don't add per-heartbeat logging in spec 031.
- **No public domain yet**, for email with DKIM. Not decided.
- **After v1 GA:** the full test pass on real hardware; releases (tags,
  semver, changelog) and branch protection on `main`; Runbooks and a
  HolmesGPT POC (PRD "After v1 GA").

## Standing instructions

- Setup wizard: every required capability shows a recommended default
  (clearly labelled) plus alternatives. See `docs/PRD.md`, "Setup wizard
  philosophy".
- Run `contract-guardian` before every commit touching `core/` or
  `providers/`.
- Keep this file current at natural checkpoints, and short. Rewrite
  stale sections, don't append.
