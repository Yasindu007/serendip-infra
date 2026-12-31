# Verification: Spec 041, Node pools and cluster access

In progress. T004 (placement) and T005 (moving without an interruption) are here so far. What was seen on kind and what still needs staging are kept apart.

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

## Not seen yet

- **T005 on staging:** criterion 19 with Cilium, three times. Not run yet.
- **On staging (T016):** Cilium instead of kindnet, real K3s machines that join with their agents, and a machine lost for real.
- **Replicated storage** with pools: refused until T009 (RP-390), in unit tests only.
