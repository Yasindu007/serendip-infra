# Verification: Spec 041, Node pools and cluster access

In progress. T004 (placement) to T008 (promoting workers) are here so far. What was seen on kind and on staging, and what still needs staging, are kept apart.

## T004 on kind, with the real platform (2026-12-31)

A throwaway cluster of four machines (`t041-place`, Kubernetes 1.36.4, kindnet), `serendipd` built from this branch, set up through the setup API: ThunderID, OpenBao, kgateway and OpenChoreo, then the builds package.
Kind has no agents, so the four machines were written into the test store by a small program: one control plane, one each in the platform, apps and `gpu` pools. The apps are nginx, and `octocat/Spoon-Knife` built from source.

| # | Check | Result |
|---|---|---|
| 1 | ThunderID | **PASS.** In the platform pool; its sign-in configuration answers through the gateway. No person signed in |
| 2 | OpenBao | **PASS.** In the platform pool; restarted there, ready within 18 s, with the platform's priority. No secret was written |
| 3 | OpenChoreo | **PASS.** In the platform pool; its API restarted there |
| 4 | An app that asks for a named pool | **PASS.** Only ever on the `gpu` machine, also while borrowing |
| 5 | A build, pulled on another machine | **PASS.** Built on the apps machine, kept on the platform machine, pulled back through the relay; the site answers |
| 6 | Borrowing | **PASS.** Lent 92 s after the apps machine was stopped. Running apps moved after 5 min 17 s, most of it Kubernetes' own five minutes. All on the PC's clock: the cluster's runs apart from it, so its own times aren't used |
| 7 | After it's back | **PASS.** Lending ended within 26 s; new copies went to the apps machine. The copies that had moved stay until they next start (T005) |
| 8 | Apps with files | **PASS.** Never borrowed: it waited, saying why, and ran 8 s after the machine was back. Asked to go to `gpu`: refused, still running. Two machines that hold files: refused a move into `gpu` |
| 9 | Placement policies deleted | **PASS.** Back after 13 s. Four apps and the registry were restarted meanwhile: each in its own pool, without its priority, and readiness said so |
| 10 | Audit entries | **PASS.** Lending, taking back, a rule missing and a rule back, on the pool's own activity. The general list leaves out what Serendip does by itself (spec 035) |

Also, from T004's own list:
- **PASS:** a platform service on a machine full of borrowed apps (criterion 25). With 99% of the processor asked for, ThunderID pushed one borrowed copy out and was ready in 4 s.
- **PASS:** with borrowing off, restarted apps waited, nothing was lent, and they ran again once the machine was back.
- **PASS:** nothing of the platform's, the apps' or the builds' ran on the control-plane machine, except the registry's relay, which every machine has (RP-391), and kind's own storage helper, which was there before.

**With stand-in pods only:** a policy that fails rather than is missing (`TestPlacementLive`), a taint removed by hand, and the refusing policy (`TestPlacementReconcilerLive`). A real K3s agent's label and taint at its join: T004 in `tasks.md`.

## T005 on kind: going back without an interruption (2026-12-31)

A throwaway cluster of four machines (Kubernetes 1.36.4, kindnet), with the gateway and OpenChoreo put there by Serendip's own installers. The apps were deployed through the real provider, and the placement's reconciler ran against the cluster
(`cmd/serendipd/return_live_test.go`; no full `serendipd`, and no real person or sign-in). The app takes 4 s to start, 200 ms to answer, and dies at once when told to stop. 20 requests a second through the gateway, half on new connections.
Except in the last row, the clock was put forward for the waits of ten minutes, eight and an hour.

| Check | Result |
|---|---|
| Criterion 19: an app goes back, three times | **PASS.** 0 failed of 801, 801 and 800. Each was back in 17 to 19 s |
| A new copy that never opens its port | **PASS.** 0 failed of 901. The old copy went on, the app stayed Deployed, and the new copy was taken away again |
| A machine that failed three times in an hour | **PASS.** Its kubelet was stopped three times. Not used after 50 minutes, used after an hour; the app's line says why. One failure was over before Serendip looked, and still counted |
| A new version of Serendip | **PASS.** The app moved to a release with the new type and its copy wasn't restarted. It got the check and the wait at its next deploy |
| A volume added, then taken away | **PASS.** Stops first with it, one by one without it |
| The real ten minutes, with nothing put forward | **PASS.** 0 failed of 13,801 in eleven and a half minutes |

**How long a sudden failure takes:** `testdata/t005-sudden-failure.md`. One copy was away for 5 min 17 s, 4 min 33 s of it Kubernetes' own wait. Whether to shorten that is the user's to decide.

## T005 on staging: Cilium and real machines (2026-12-31)

`stage.serendipinfra.com` (K3s, Cilium, HTTPS through the gateway), with this branch's build put on it after a backup. The same app and the same 20 requests a second, called from stage-1. A machine was cordoned in Serendip, the app borrowed, the machine came back.
Scripts and outputs: `testdata/trials/staging-return/`.

| Check | Result |
|---|---|
| Criterion 19: an app goes back, three times | **PASS.** 33 returns by cordon, the first with ten minutes on the other machine. All went back. 31 had 0 failed requests, the last 27 in a row (27,018 requests) |
| The other two | 1 failed request each, near the switch. Most likely staging's own fault below, not proven for these two |
| A machine powered off for real | **PASS.** The app went back after the ten minutes; nothing failed during the switch. 1 of 16,801 failed, 2 min 25 s before it, while nothing moved |
| How long the app was away then | **5 min 50 s.** Seen dead after 47 s, the platform's machine lent after 67 s, the new copy answering after 351 s |
| A new version of Serendip | No app restarted right after it. The release it made then restarted two test apps once, `web` and the development `whoami`: they were deployed before tracing was installed and got its variables (`application-platform.md`, "Upgrade") |

- **About one connection in 20,000 hangs on staging without any move** (RP-394): 4 of 65,802 requests to an app that stayed where it was, and 1 of 38,377 with nothing moving at all. The encrypted session never starts, so the app never gets the request.
- **Two power-offs before that gave no valid measure,** and two findings. With most machines off, Kubernetes moves nothing (RP-393). A machine with a mark that isn't ours counts as room (RP-395).
- **For T015:** the update replaced the gateway's pod before the machines had their pools, so it landed on an apps machine without its priority, and stays there until it next starts.

## T006: two copies, and a machine that fails (2027-01-01)

**On kind** (four machines, Serendip's own installers for the gateway and OpenChoreo, `cmd/serendipd/spread_live_test.go`), 20 requests a second:

| Check | Result |
|---|---|
| Criterion 26: a new version, one that's never ready, two over each other, one with a machine closed | **PASS.** 0 failed of 2,201. On two machines each time; with one closed both were on the other, and apart again once there was room |
| Either machine drained under a two-copy app | **PASS.** 0 failed of 1,201. The run before failed 148: the gateway's controller, left on an apps machine by the setup, was drained too. In Serendip it's kept on the primary |
| Criterion 27: an app that writes down each request's number, killed before, during and after it answers | **PASS.** 1,200 numbers, 300 for each of `GET`, `POST`, `PUT`, `DELETE`; 29 kills; 521 seen, none twice |
| An app that answers 500 by itself | **PASS.** All four copies go on answering |
| A machine cut off: two copies | 8 of 1,600 failed, in the first seconds, all sent already |
| A machine cut off: one copy, `recovery: fast` | Away for 1 min 58 s; the old copy ran on meanwhile, and stopped 26 s after the machine was back |
| T005's checks again | **PASS,** all but the real ten minutes, which weren't repeated |

**The gateway's settings compared** (`testdata/trials/gateway/`), one machine cut off for 55 s, 1,300 requests each. With 3, 4, 6 and 8 retries: 59, 37, 13 and 8 failed. Leaving copies out after 5 failures, with 3 retries: 8. With no settings at all: 406.

**On staging** (K3s, Cilium, seven machines; `testdata/trials/staging-loss/`), stage-5's network switched off for 7 minutes:

| App | Away | Failed |
|---|---|---|
| Two copies (the default gave them) | Never | 8 of 11,200 |
| One copy, `recovery: fast` | 1 min 53 s | 2,265 of 11,200 |
| One copy, the usual wait | 5 min 55 s | 7,109 of 11,201 |

- **Two copies ran at once** for 5 min 5 s with `recovery: fast`, and for about 1 min with the usual wait: in both until 7 s after the network was back (RP-396).
- **What Serendip said meanwhile** fitted: "stage-5 is off. It goes on with one copy", and for the slow one back by 05:20, which was 05:19:25.
- **The gateway's own configuration,** read back there: `connect-failure` is the only retry condition, and nothing else sends a request again.
- **The update** restarted no app. Apps in two Environments pinned to an older release don't have the new label yet (RP-397).

## T007: the CLI and assistants (2027-01-01)

In tests only, through the real API and the real `serendip mcp`; no cluster was used.

| Check | Result |
|---|---|
| The parity test | **PASS,** with the whole `api`, `cmd/serendip`, `mcp` and `core` suites |
| An assistant can't change a pool without an Approval: an agent that's Owner, and an Owner's assistant | **PASS.** Making, changing and deleting a pool and writing the machine are refused; the move waits for a person, whom it can't be |
| One copy asked for: a Deployment by hand, a promotion, a template | **PASS.** One from the start, kept by the next promotion |

## T008: promoting workers (2027-01-01)

On four throwaway machines on Google Cloud (Mumbai: staging's disks use all of the trial's room in Singapore), installed with `install.sh` and joined with their agents: K3s 1.36.4, Cilium, the whole platform, Ubuntu 24.04, 2 processors and 8 GB each.
Deleted afterwards. Scripts and timelines: `testdata/trials/promotion/`. Two apps ran: one with two copies, asked four times a second, and one with a volume on t008-4.

| Check | Result |
|---|---|
| One Approval gives three members | **PASS.** 5 min 8 s, on a datastore that was replicated already. With the conversion first, the steps up to the promotions took another 6 min 40 s |
| A machine with a volume | **PASS.** The plan made before the volume existed was replaced within 30 s; the new one left t008-4 out and named `shop/data`. Its file was there at the end |
| A step made to fail (t008-3's way to the API blocked during its join) | **PASS.** Stopped at step 8 of 9 after its 5 minutes, said the state; two members stayed up |
| It can go on | **PASS.** A new plan within a minute, its approval saying where the last stopped: a snapshot, t008-3 first, the check. Three members 2 min 20 s after the Approval |
| `serendipd` restarted during steps 5 and 7 | **PASS.** The plan went on; nothing ran twice |
| Requests to the two-copy app, both stops included | **PASS.** 0 failed of 5,583 |
| The Kubernetes API during the promotions | **PASS.** 0 failed of 1,671 checks |
| The window with two members | 2 min 26 s (RP-399) |
| One of three members stopped | **PASS.** 0 failed of 116 API checks in the next minute, and a write went through |
| Two of three stopped: the written recovery | **PASS.** The API stopped, as said; `--cluster-reset` brought it back in 25 s with the last write; apps ran on. Both lost members were then removed by Serendip, uninstalled by their agents |
| The plan's snapshot restored by the written commands | **PASS.** The checksum matched; the API was back after 25 s. What was written since was gone, and a machine removed since was listed again (now in the guide) |
| Node identity | **PASS.** Each promoted machine has the same name and address, a new record in the cluster. Its Serendip Node and its agent's credential stay. Its certificates are made by its own join, as its old installation is deleted first; they weren't looked at one by one |
| What's reported | **PASS,** after a fix. During the stop: *tolerates 0 failures*, and *t008-3 may be a member too*. At the end the control plane survives one machine and the whole is still *single-instance*: Serendip, the platform's services and storage have one copy. Apps were called available on four machines, while they only start in the Apps pool, which had one left: fixed |

**In tests:** each way a promotion can stop, and the next plan finishing it; a restart of `serendipd` before every pass; a lost write; a volume that appears in the middle; a member that's down; a person's cordon, drain or removal meanwhile; five and seven machines.

**Not measured:** how long the API was away during the backup and the conversion (that probe was broken; the steps took about 35 s each).

## T009: moving the platform's services (2027-01-01)

On throwaway machines on Google Cloud (Mumbai), installed with `install.sh` and joined with their agents: K3s 1.36.4, Cilium, the whole platform, Ubuntu 24.04; the primary with 4 processors, the others with 2 and 8 GB. Deleted afterwards. Scripts: `testdata/trials/service-move/`.

| Check | Result |
|---|---|
| People, Secrets' values, apps and images are the same before and after | **PASS,** after each of six moves. Secrets by their values' hashes; `admin` signs in; a token from before the move still works, so the signing keys are the same; the image's bytes; no app restarted |
| Each interruption is measured | **PASS.** Table below. The gateway was never away, nor was Serendip by a move |
| A copy that fails leaves the service where it was | **PASS.** `serendipd` killed in the middle of the copy of the logs: back on the old files after 56 s. No room, a file that differs, a service that doesn't start: in tests |
| Nothing moves without its Approval | **PASS.** Nothing stopped before it |
| No old volume goes without its Approval | **PASS.** All old files on disk until the second Approval, all gone after it; those of a failed move are named as such |
| The old volumes also hold a machine where it is | **PASS.** A machine with them was refused a named pool |

| Service | Files | Away |
|---|---|---|
| Secrets | 18 KB | 13 to 16 s |
| Sign-in | 2 MiB | 14 to 15 s |
| The image registry | 30 MiB | 12 s |
| Logs and traces | 516 MiB | 43 s |
| Metrics | 1 MiB | 39 s |
| The log and metric queries | | 12 s |
| The backup before it: Secrets and sign-in | | 9 to 14 s |

**`serendipd` killed (`kill -9`) in the middle,** the service's time away by a check twice a second:

| When | What happened |
|---|---|
| Secrets, before its volumes were changed | Back on its old files. 16.5 s by the check, 44 s by Serendip, which waits until it's sure |
| Sign-in, before its volumes were changed | Back on its old files, 23.5 s |
| Logs, 6 s into the copy | Back on its old files, 56 s |
| Metrics, starting on its new files | The move went on by itself, and finished |
| **Sign-in, when none of its volumes was there** | Finished from the cluster's own record before sign-in was set up, 27.5 s; the whole move succeeded |
| During the backup before the move | The plan failed and nothing had moved. A new one was offered |

**Replicated storage in a named pool (RP-390),** on four machines: Longhorn installed while one was in a named pool. Its parts ran there, a volume attached in 14 s, its file was read on another machine and back, and an app deployed by Serendip into the pool has 2 of 2 copies.
On an install from before, the setting waits while any volume is attached: Serendip reads that, and refuses the pool until it's in use.

**In tests:** the mover on a simulated cluster, killed at every single write in both directions; each step of a move stopped and gone on from; a service that doesn't serve after an unwatched switch (both sets kept, a person decides); a backup, a package's job and a sign-in change kept off a service that moves. On two kind machines with 190 MiB: 15.7 s and 23.1 s.

**T010's investigation:** `testdata/t010-findings.md`, on the same cluster.

## T010: `kubectl` through Serendip (2027-01-02)

Kubernetes 1.36.4 each time. Three ways of trying, and what each one shows:

| Where | What's real | What isn't |
|---|---|---|
| **A.** Straight at the API server, as the person, on kind (`TestLiveAccess`) | Kubernetes' roles and admission rules, alone | Serendip's own check isn't in the way |
| **B.** The `kubectl` program through Serendip's handlers, on kind (`TestLiveKubectl`) | `kubectl` 1.32, Serendip's check, the cluster | Signing in, and the gateway |
| **C.** A whole install with `install.sh` on Google Cloud (`testdata/trials/kubectl/`) | Everything, the sign-in included; plain HTTP requests instead of `kubectl` | The gateway and a domain |

**Tested, and seen to hold:**

| Check | Result | Where |
|---|---|---|
| 12. Who may do what: no role, Reader, Contributor, Owner, an Owner of a Project | PASS | tests, B |
| 13. A blocked person's open watch ends | PASS, 6 ms after the block. Losing the role: at the next look, 30 s at most | B, tests |
| 14, 31. Each way of T010's findings is refused: Secrets, tokens, roles, certificates, charts, host access, the kubelet, routes, a borrowed identity | PASS, by Serendip and again by the cluster alone | A, B, C |
| Zero by scale, patch, apply and a whole new object | PASS: "needs an Approval" | A, B, C |
| 15. An assistant, an agent and an API key get nothing | PASS | tests, C (the key) |
| 16. Activity has who, what and which fields, no value | PASS. Without an entry the change isn't made | tests, B, C |
| Everyday work: create, apply (also server-side), scale up, restart, logs, `describe`, `exec`, `port-forward` | PASS | B |
| 32. A new namespace is *baseline* from its first moment; one with something that doesn't pass is left and named; a weakened one is put back | PASS | A, C |
| 33. Apps with a Secret, a secret file, an identity and a volume; a build from source; a backup and a restore go on | PASS, with nothing refused by the pod rules | C |
| 34. An assistant's `recovery: fast` waits for the app's Owner, and is checked again when it's carried out | PASS | tests only |
| Reading only on *report*, while paused, or with a rule missing | PASS | tests |

**Found by trying it, and fixed:** Serendip's own volume backup asked for a right that *baseline* refuses, so backups would have stopped; `kubectl create namespace` and `scale` send a binary form that was refused; reading who did what was closed to API keys and assistants. The last one was fixed after C, and is in tests only.
**Found by the contract review, and fixed:** a change that called itself a watch, or a delete that called itself a dry run, was made without an entry; a CronJob's pods could borrow an app's labels; watches and followed logs had no end.

**Limits that stay:** RP-387 (root on a machine, credentials from before, the platform's own accounts, tokens' life: spec 039, and it blocks GA), RP-406 to RP-410.

## Not seen yet

- **T010, for T016:** through the real gateway with its domain and certificate (websockets for `exec` and `port-forward` too), on staging; `room` on the L480 and every namespace there checked before the rules are put on; an assistant's request for `recovery: fast`, signed in for real.

- **T009, for T016:** on staging, with its real data and domain; a move while apps are busy; an older Longhorn getting the setting after its volumes are detached. Apps reading Secrets, and sign-ins, during a move fail for the seconds above.

- **T008, for T016:** five and seven real machines, and a demotion on them. Serendip's own store isn't on the other members: losing the primary for good is still "Recovering from a lost machine".
- **T008 with replicated storage:** a copy made again between two promotions, in unit tests only.

- **T006, for T015:** the alert's text in a real message. The final build on staging, which had one from just before T006's commit. The machine with the gateway, and a control plane of three, as a failure's text.
- **T006, for T013:** Home's line in a browser, with a machine off.
- **T006, for T009:** replicated volumes, as a failure's text.
- **T007, for T015:** its commands against a real cluster.
- **On staging (T016):** Cilium instead of kindnet, real K3s machines that join with their agents, and a machine lost for real.
- **Replicated storage** with pools: moving a machine that has copies into a named pool stays refused (RP-390).
