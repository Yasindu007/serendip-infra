# T005: how long a sudden failure takes (2026-12-31)

Asked for by the user. One apps machine of two was killed (a power cut), then cut off from the network, with seven small apps on it. How to run it: `trials/loss/loss.py`; what it said: `kill.out` and `cut.out` beside it.

**In short:** an app with one copy was away for **5 min 17 s**. 4 min 33 s of that is a wait Kubernetes gives every pod, and it can be set for one app. With 60 seconds instead of 300 it was away for 1 min 40 s. The price is that both copies run at once when a machine is only cut off.
**Nothing is changed.** The choice is the user's, at the end.

**A sudden failure is never without an interruption,** not even with two copies: about a quarter of the requests failed until Kubernetes saw that the machine was dead.

**About the times:** they're this PC's. The test cluster's own timers run 10% fast (55.7 s of its time in 50.6 s), so its 300 s took 273. On a real machine, count about a tenth more: near 6 minutes instead of 5 min 17 s. T004's times have the same error.
**On real machines** (staging, the same day, one run): 5 min 50 s.

## Where the time goes

One copy, no files, the machine killed at 0 s:

| Step | Takes | Who |
|---|---|---|
| Finding the machine dead | 40 s, and 49 s when it was cut off | Kubernetes, one setting for the whole cluster |
| The pod's wait on a dead machine | **273 s** (300 by its own clock) | Kubernetes' default for each pod, and a pod may name its own |
| Eviction, a new copy made, a machine chosen | under 0.2 s | Kubernetes |
| Image pull | none here. 8 s for nginx (21 MB), 10 s for Python (43 MB) on this PC's connection | The first time a machine runs that image |
| Starting, until it answers | 5 s, 4 of them this app's own | The app |
| **Together** | **317 s** | T004 saw the same, 5 min 17 s, with the real platform |

**Serendip's own passes** cost nothing today: it saw the machine off after 62 s and lent the platform's machine after 92 s (T004), long before the pods' wait ended. With a wait of 30 s or less, lending would become the slowest step.

## By the pod's own wait

| Wait | Killed: new copy answers after | Cut off for 100 s: both copies ran at once |
|---|---|---|
| 300 s (today) | 317 s | not at all: the first copy went on after the network was back |
| 60 s | 100 s | 25 s |
| 30 s | 72 s | 52 s |
| 0 s | 45 s | 80 s |

A machine that was only cut off keeps running its copies, and Kubernetes can't stop them until it's back. In the 100-second cut, the old copies also answered some requests after the network came back, until they were told to stop. With 300 s the same happens, only in longer cuts.

## Kept apart

| What happens | Requests at 20 a second | Interruption |
|---|---|---|
| A planned move: a deploy, or going back after borrowing | 0 failed of 2,402 in three runs, through the gateway | None |
| A new copy that never gets ready | 0 failed of 901, through the gateway | None: the old one goes on |
| A drain | Not measured here: T006 | |
| A machine dies, **one copy** | All fail for 317 s | 5 min 17 s |
| A machine dies, **two copies on two machines** | 247 of about 900 fail in the first 40 s, and a few after | 40 s of half the new connections waiting or failing |
| A machine dies, **an app with files** | All fail | Until the machine is back, and 9 s more |

- The last three went to the apps' Services inside the cluster, not through the gateway. What the gateway can do for two copies is T006's.
- **With two copies the pods' wait changes nothing for the callers:** 239 failed with 30 s and 247 with 300 s. Only finding the machine dead counts.
- **An app with files doesn't move,** whatever its wait: its disk is on that machine. A second copy was made at once and waited.

## Can it be shorter?

**Yes, for an app without files,** with the pod's own `tolerationSeconds`. No setting of the whole cluster and no scheduler of ours. What it costs:

| Concern | What was seen, or follows |
|---|---|
| Cut-off networks | Both copies run until the network is back. A shorter wait makes it happen in shorter cuts: over about 110 s instead of 6 minutes |
| A machine wrongly thought dead | The same. It isn't undone: the app goes back by itself ten minutes later, without an interruption |
| Two copies at once | Harmless for most websites. Not for timed jobs, or an app that takes work from a queue and expects to be alone. They have the risk today, in cuts over 6 minutes |
| A restart of the machine | One under about 110 s moves nothing. A longer one moves apps that today wait for it. They're away either way |
| Running out of room | Copies that don't fit wait, as today, only sooner. The platform's services go first (decision 14) |
| Split brain | Nothing here keeps shared state. An app with files is left out |
| Apps with files | **Must stay at 300 s.** The disk doesn't move, so nothing is won, and with replicated storage two copies could write to it |
| Many machines gone at once | Kubernetes stops evicting when most of a cluster is off. Seen on staging the same day: nothing had moved after ten minutes (RP-393) |

## For the user to decide

**Decided, 2026-12-31: B,** for eligible apps only, and turned on by the app's owner where Serendip can't establish that it's safe (`spec.md`, decision 7). Built in T006.

- **A. Leave it.** One copy: about 6 minutes on real machines. Two copies are the answer for an app that matters (T006).
- **B. 60 seconds for apps without files (suggested).** About 2 minutes instead of 6. Lending is ready by then, short network faults and quick restarts still move nothing, and an app can ask for the old 300 s when two copies at once would hurt. A running app gets it when it next starts, never by a restart of ours.
- **C. 30 seconds.** About 1 min 20 s, but lending then is the slowest step, so little is won when there's one apps machine, and more short faults move apps.

None of them makes a sudden failure free of interruptions.
