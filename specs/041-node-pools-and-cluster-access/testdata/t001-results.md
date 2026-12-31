# T001: the trials (2026-12-31)

On a throwaway k3d cluster of four machines with K3s v1.36.4, the version Serendip installs, with the gateway and OpenChoreo put on by Serendip's own
installers. How to run them again: `trials/README.md`. The cluster is deleted.

**In short:** every decision can be built. Two needed a change (3 and 6) and one an addition (the gateway, for a machine that dies). They're in `plan.md`,
marked, and wait for the user's yes.

## Placement (decisions 2 and 3)

| Question | Answer |
|---|---|
| Does an admission policy place everything? | **Yes.** 14 pods of four kinds, all in their pool on the first try. A DaemonSet still ran on all four machines, and nothing else on the control-plane one |
| Is borrowing a preference, as planned? | **No, that's a mistake.** With the apps machine off, 3 of 6 borrowed apps went to the machine kept for a *named* pool: a preference lets work go anywhere |
| What works instead? | Each machine has a label for every pool it takes work from. A pod **must** match it, and **prefers** its own pool. Lending is then a label on the lender |
| Does turning lending on free work that waits? | **Yes,** in the same pods, within 8 s. With the rule in the pod, they'd have to be made again |
| Does taking the label away move what runs? | No |
| A policy that fails, or is deleted? | Pods start, unplaced, both times |

## Going back after borrowing (decisions 4 and 5)

20 requests a second. The app takes 4 s to start, 200 ms to answer, and dies at once when told to stop.

| Through the gateway, an app deployed by OpenChoreo | Failed |
|---|---|
| Today | **42 of 721** |
| Readiness check on the port, 5 s wait before stopping | **0 of 561, 0 of 560, 0 of 561** |
| The new copy has nowhere to run | 0 of 401: the old one goes on |

| Straight to the app, without the gateway | Failed |
|---|---|
| Today | 75 of 561 |
| Readiness check only | 17 of 560 |
| Both | 2 of 561, both on connections the caller had kept open |
| Both, two copies | 3 of 560, the same kind |
| Both, the new copy never starts | 0 of 560 |

- An app that calls another keeps connections open past the gateway, so a few of its requests can still fail, unless the called app finishes what
  it has when told to stop. The spec's answer 4 allows it. The docs must say it.
- One earlier run failed 66 of 601. The calls had begun before the borrowed copy was up: repeated without any going back, the same failures came in the first
  4.4 s. The script now waits for the copy, and the three runs above are with that or with the copy seen ready.

## What OpenChoreo keeps (decisions 5 and 6)

| Question | Answer |
|---|---|
| Readiness check, wait, spreading | **Kept.** They come from the component type, so they reach an app at its next deploy; a running one isn't restarted |
| A restart | **Kept,** also through a later deploy |
| The pool's label on the app's namespace | Kept |
| Spreading beside a preference | **A new version went to the lender though its own machine was free:** the old copy counted for the spreading. Counting only copies of the same version (`matchLabelKeys`), and lending only while the pool has no machine on, ended it |

## Two copies (decision 6, criterion 20)

| What happens to one of two machines | Failed |
|---|---|
| Drained, either one | 0 of 401, 0 of 400 |
| Dies, as planned | **555 of 1,401:** half of the requests for about 50 s, until Kubernetes notices |
| Dies, and the gateway's controller was on it | 825 of 1,701, and it hadn't ended after 80 s: nobody told the gateway |
| Dies, with the gateway set to try the other copy | **25 of 1,301, then 6 of 1,200** |

- The gateway settings: give up connecting after 1 s, try again **only when no connection was made**, and leave out a copy that failed twice for 30 s. A request that
  reached the app is never sent again.
- The gateway's controller, and OpenChoreo's, must be in the platform pool or on machine 1, never on an apps machine.

## `kubectl` through a proxy (decisions 10 and 11)

About 100 lines of standard-library Go, checking the person on every request and passing it on under their name.

| Question | Answer |
|---|---|
| Reading, changing, being refused | Work. The refusals read as `kubectl`'s own, a Reader's for Secrets included |
| Acting as somebody else | Refused |
| A command, its exit code, a shell's input | Work, with WebSocket and with the older SPDY |
| Port-forward | 20 of 20 requests, and 5 of 5 over SPDY |
| 20 MB out of a command | 3.7 s |
| 50 open watches | 14 MiB, about 280 KiB each. The limit on Serendip is 256 MB, so open streams need a limit: 50 in all, 10 a person |
| Somebody is blocked | Their shell ended after 2.3 s and all 51 watches with it, looking every 5 s; the next command says to sign in again. Looking every 30 s, as planned, means at most 30 s |

## Not tried here

- Cilium, which installs use: this cluster has K3s' own network. T004 and T005 repeat their parts on staging.
- An app with a volume, and a machine shut down without a drain. T006.
