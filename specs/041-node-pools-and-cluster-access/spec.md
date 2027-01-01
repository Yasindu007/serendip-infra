# Spec 041: Node pools, and cluster access from your own PC

Status: Approved by the user, 2026-12-30, with the answers at the end.

Epic: #724, tasks #725 to #740.

Order: after spec 040, before spec 039 (pre-GA tightening), so 039 also covers the new access.

Azure analogue: **AKS**: system and user node pools, `az aks get-credentials`, and Entra ID sign-in for `kubectl`
with Azure RBAC for Kubernetes.

## Problem

1. **Everything of the platform's shares one machine.** Sign-in, secrets, the application platform and Serendip itself run on
   the first machine, beside the control plane. A busy app can take memory from them, and they from it. Measured on
   staging, 2026-12-30: 40% of the first machine's memory is used, and about 15% of each other one's.
2. **Nobody can say what a machine is for.** A machine is a control-plane member or a worker. There's no "this one is for
   the platform" or "this one is for apps". `standard-5` describes it, and it was never built.
3. **Workers that already joined can't become control-plane members** (RP-198). Staging has one member and four
   workers, so it can't reach the layout below without removing machines and joining them again by hand.
4. **`kubectl` means logging in to a server.** It works on the first machine only, as root, with rights to everything. Nobody can
   see who ran what, and a person's Serendip roles don't count.

## The layout asked for (the user, 2026-12-30)

| Machine | Pool | Runs |
|---|---|---|
| 1, 2, 3 | Control plane | The Kubernetes API server, etcd, controllers |
| 4 | Platform | Serendip's infrastructure and services |
| 5 | Apps | Customers' applications |

**What it protects, honestly** (constitution 6):

- Losing one control-plane machine: Kubernetes keeps working.
- Losing machine 4: sign-in, secrets and platform changes stop until it's back. Apps that run keep running.
- Losing machine 5: every app on it stops for about 5 minutes, then starts on a machine it may borrow (item 5). With a second apps machine,
  production apps with two copies keep running.
- Serendip itself stays one instance on the first machine, and the domain's names point there (RP-171, RP-309). So this layout
  separates work; **it doesn't make the platform highly available.** That takes two machines in each pool and
  platform services that can run twice, which is a later spec.

## Scope

### In

**A. Node pools**

1. **Three built-in pools:** control plane, platform and apps. Every machine is in exactly one. *Azure:* a pool's mode, System or User.
2. **More pools for apps,** with a name, such as one for machines with a graphics card. A Component or an Environment
   can ask for one by name.
3. **Choosing the pool** when a machine joins (Serendip recommends one, the approver decides), and changing it later. A change that moves
   running work says what moves and what is interrupted, and waits for an Approval.
4. **Work goes to its pool:** platform services to platform, apps and builds to apps. Agents that every machine needs run on all.
5. **When a pool has no machine that's on,** its work either waits or borrows another machine. Set per pool: by default apps
   may borrow platform machines. Work with a volume on its machine's own disk can't: it waits, and the console says so. That's most
   platform services today, sign-in and secrets included (measured on staging: 8 volumes), so the platform pool doesn't borrow.
   When the machine is back, borrowed apps return by themselves without an interruption: a new copy starts there, and the old one stops
   once the new one answers.
   **People are told** what happens to an app when its machine fails, before it does and while it does.
   **Two copies:** with two or more apps machines, a new production app gets one copy on each by default, and can be set back to one. With one
   apps machine it's a choice. An app with a volume keeps one copy.
6. **Small installs don't change.** One machine is all three pools, with nothing to set up and no added idle cost.
7. **From workers to three control-plane members:** a plan that promotes machines which already joined, approved
   once, one at a time, each step checked before the next (closes RP-198).
8. **Moving platform services** from the first machine to the platform pool, with their data. A platform backup comes first; the
   interruption is told beforehand and measured.
9. **The Nodes page** shows machines by pool: what's on, how full each is, and what losing a machine would stop.

**B. Cluster access from your own PC**

10. **One command,** such as `serendip kubeconfig`, sets up `kubectl` on a person's own PC. Nobody logs in to a machine for it, and one
    sign-in shows the whole cluster. *Azure:* `az aks get-credentials`.
11. **As themselves.** `kubectl` signs in through the same sign-in page. No shared administrator file leaves the server.
12. **Rights follow Serendip's roles** at the whole platform: a Reader reads, without Secrets' values; an Owner may change
    apps' objects and their own, nothing of the platform's and nothing that belongs to the whole cluster (ADR 0039, narrowed 2026-12-31). Nobody else gets in.
13. **Blocking, signing out everywhere or taking the role away** ends it, within minutes that the spec's tests measure.
14. **On a private network only.** The address used is one the PC already reaches, by LAN, VPN or Tailscale. Serendip opens nothing to
    the internet, and says when the address can't be reached. Tailscale is one way to do it, never a requirement.
15. **Who ran what:** each change made this way is recorded with the person's name.
16. **An AI assistant gets none of this,** whoever it acts for (constitution 5).

### Out

- Two or more copies of sign-in, secrets or Serendip itself.
- Machines that are added and removed by themselves (autoscaling).
- A managed bastion, or SSH to machines through Serendip.
- `kubectl` limited to one project or environment.
- Graphics cards themselves. A named pool makes room for them; the Google trial allows none.
- Machines on different networks in one cluster.
- A role for one stage across every project, or for one app in one environment. That's a spec of its own.

## Affected resources and capabilities

- **Node:** its pool, and changing it. A new resource for pools.
- **Component, Environment:** which pool their apps ask for.
- **Compute capability:** placing work, and access to the cluster as a person.
- **Every platform service's provider:** where it runs, and moving it.
- **Identity:** signing `kubectl` in.
- **Authorization:** who may get cluster access, manage pools and move machines between them.
- **Topology planner, approvals and audit:** the promotion plan, pool changes, what was run with `kubectl`.
- **Docs:** `deployment-profiles.md`, `authorization.md`, `operations.md`, the staging guide.

## Staging

**What was measured** (2026-12-30, idle, one control-plane member): the first machine uses 3.4 GB of memory and a quarter of its 2 processors. Of
that, Kubernetes' server takes 1.7 GB. Each other machine uses 1.2 GB, nearly all of it what every machine runs.

| Machine | Pool | Size | Why |
|---|---|---|---|
| 1 | Control plane | 2 processors, 8 GB | Also runs Serendip itself and the domain's entry |
| 2, 3 | Control plane | 2 shared processors, 4 GB, to be tried; else 8 GB as now | Kubernetes' server and what every machine runs, about 3 GB. K3s asks for 2 processors, and Serendip for 4 GB |
| 4 | Platform | 2 processors, 8 GB | About 1 GB of services today, room for builds and logs |
| 5 | Apps | 2 processors, 8 GB | The apps |

**Seven machines** (the user, 2026-12-30): 3 control plane, 2 platform and 2 apps. The trial allows 12 processors, so machines 6 and 7 have
1 processor and 4 GB each, which a worker runs on (seen the same day). The second apps machine keeps production apps with two copies up when
one stops. A second platform machine doesn't do that for sign-in and secrets, whose data is on one machine's disk.

**Which machines can be off:**

| On | Machines | What works |
|---|---|---|
| 5 | All | Everything; one of 2 and 3 can fail |
| 3 | 1, 2 and 4 | Everything, apps borrowing machine 4. No control-plane machine can fail |
| 0 | None | Nothing; only the disks cost |

Seven is the normal size, and any of 5, 6 and 7 can be off with apps borrowing machine 4. One or two can't work: three members need two on, and sign-in and secrets need machine 4. An app with a volume on machine 5 waits until it's on.
The script and the scaling by use (`scripts/staging-idle.py`) learn these three states, so the least that runs becomes three machines. Going back to one member, by the plan that exists, makes one machine enough again.

## Acceptance criteria

1. On staging, the seven machines end up as in the table, starting from one member and six workers, without reinstalling Serendip.
2. After that, platform services run on machine 4 and apps on machine 5. Machines 1 to 3 run only the control plane, Serendip itself, the
   gateway with its controller, and what every machine needs. After machine 4 was off, OpenChoreo's controllers may be on machine 1 until their next restart.
3. With one control-plane machine other than the first off, `kubectl`, the console and the apps keep working.
4. With machine 5 off, its apps start on machine 4 if borrowing is on. If it's off, or an app has a volume on machine 5, it's shown as waiting, with the reason.
5. With machine 4 off, running apps still answer, and the console says what doesn't work.
6. An app sent to a named pool runs only there.
7. Moving a machine to another pool shows what moves, waits for an Approval, and loses no volume.
8. Moving the platform services keeps people, secrets, apps and their data. The interruption is measured and close to what was announced.
9. A failed step of the promotion or the move stops, says what state the cluster is in, and how to go on.
10. A one-machine install, new or updated, behaves as before, with no measurable change of idle memory or CPU (constitution 4).
11. From a PC that never held a server's file, one command and one sign-in make `kubectl get nodes` show every machine.
12. A Reader can list pods, and is refused a Secret's value and every change. A person with no role on the whole platform is refused.
13. A blocked person's `kubectl` stops working within the time measured and documented.
14. An Owner's `kubectl` change to a platform object is refused, as today.
15. An assistant is refused cluster access through the API, the CLI and MCP.
16. Activity shows who changed what with `kubectl`.
17. Pools and cluster access can be managed in the console, the CLI and the API alike (constitution 7).
18. The console never calls this layout highly available, and names what a lost machine stops.
19. A borrowed app under steady requests goes back to its machine, and no request fails. If the new copy doesn't start, the old one goes on.
20. With two apps machines, a production app with two copies answers every request while either machine is stopped in an orderly way, and
    what a sudden loss costs is measured.
21. An app's page says what happens if its machine fails, and while it's down says why and when it should be back.
22. The user has walked through the Nodes page and `kubectl` on their own PC, and accepts them.

Added by the user, 2026-12-31:

23. With a platform machine full of borrowed apps, a platform service that restarts there starts, and a borrowed app makes room. One that started while the placement policy failed or was gone, without its priority, is reported. A borrowed app that uses all it may doesn't slow
    sign-in or secrets measurably.
24. An app never runs on a named pool's machine it didn't ask for, nor on a control-plane machine, with the placement policy working, failing and deleted. A named pool borrows only
    after a person sets it, and nothing but the platform pool ever lends.
25. With the placement policy failing or deleted, work outside its pool is reported within 10 minutes, and with borrowing off no app starts on a platform machine.
26. A new version of a two-copy app ends with its copies on two machines: also when the first try never became ready, when one machine has no room, and when a third version comes
    before the second is done. No request fails in any of them.
27. No request reaches an app twice because of the gateway: with a copy killed before, during and after it answers, for `GET`, `POST`, `PUT` and `DELETE`, each request's number is seen at most once.
28. Borrowing, going back, a drain and a machine that dies are repeated on staging with Cilium, and the gateway's times are set from those results. **Going back fails no request through the gateway,** whatever
    a sudden loss costs.
29. Every text about failure says which of the three it means: the Kubernetes control plane, an app, or the platform.
30. The console, the CLI and the docs say that blocking a person ends their access through Serendip, and that a credential they made in the cluster stays until spec 039.

Added by the user, 2027-01-01 (ADR 0040):

31. `kubectl` through Serendip does what's on the list and is refused everything else. Each way of T010's findings is refused through Serendip, and again by Kubernetes itself for the same person.
32. A new namespace outside the platform's has the *baseline* pod rules from its first moment, and nobody can take them away through `kubectl`. A namespace that was there is enforced only if what runs in it passes; otherwise it's named.
33. No Secret's value is readable with `kubectl`, nor by a workload made with it. Apps, workload identities, builds and backups go on as before.
34. An assistant's `recovery: fast` waits for a person who is Owner of the app. The assistant can't approve it, and Activity has the decision.
35. No text calls blocking a person the end of their access to the cluster while spec 039's part is open.

**Limits, said in the docs and not part of criteria 19 and 28:** an app calling another directly keeps connections open past the gateway, and a few requests on them can fail when the called app is
replaced (2 or 3 of 560 in T001); long-lived connections (WebSockets, streams) end once when their copy moves.

**Accepted for this spec only:** Serendip, the gateway and borrowing depend on machine 1.

## Answered by the user, 2026-12-30

1. **Borrowing (item 5):** on by default for apps.
2. **Owners and `kubectl` (item 12):** they can change things, not only read; the platform's own objects stay protected.
3. **Order:** before spec 039.
4. **Going back after borrowing:** automatic, without an interruption. Long-lived connections may drop once.
5. **When a machine fails:** about 5 minutes down is the default, and people are told. Two copies by default once there are two apps machines.
6. **Deleting with `kubectl`:** an Owner can't delete volumes, namespaces or machines with it.
   The plan's check found that the constitution asks more: no deleting at all but of pods that come back by themselves, and no scaling to zero.
7. **Staging:** seven machines, scaled down when nobody uses them.

## Decided by the user, 2026-12-31

1. **Narrower `kubectl` rights for Owners (item 12): approved.** They manage apps' objects and their own. They can't change protected platform resources or get unrestricted administration of the cluster.
2. **Reading a named pool is needed to ask for it: approved.**
3. **A shell in an app: accepted.** Somebody allowed to open one may destroy things inside that app's container without an Approval. The role check, the password from the last minutes, the entry in Activity and the end of
   the session when access is taken away all stay, and a shell must not lead to the machine, the platform's services or another app.
4. **Credentials and workloads that go around Serendip: not accepted as they are.** A person's access to the cluster stays tied to their Serendip identity, roles and account. Workloads keep their own rightful permissions, whoever made them, but a
   person must not be able to make another privileged identity to go around Serendip's checks, Approvals or a block. Before T010, the ways to do it are investigated with evidence, and the user gets the findings, the rules and tests proposed, and what
   each costs rightful use. What can be closed simply is closed in this spec. What remains is for spec 039 and **blocks the GA release** (RP-387, S14).
5. **The experience follows Azure's:** `az login` is `serendip login`, `az aks get-credentials` is `serendip kubeconfig`, Entra ID is the Identity capability, Azure RBAC is Serendip's authorization.
6. **Order:** 041, 042, 039.

**After T010's investigation** (2027-01-01; `testdata/t010-findings.md`):

13. **`kubectl` from a list** of API groups, resources, subresources, verbs and places; everything else is refused. What the platform owns, its identities, routes and names are protected in every namespace. That Helm charts with roles can't be installed this way is accepted.
14. **Kubernetes' *baseline* pod rules** on every namespace outside the platform's, new ones included. What's there is checked before it's enforced. *Restricted* is evaluated. Nobody can weaken it through `kubectl`.
15. **Secrets: not through `kubectl`,** Owners included, neither directly nor by a workload or a service account chosen for it. Apps and workload identities keep what they were given. Token Secrets are refused by admission.
16. **`recovery: fast` asked for by an assistant** needs an Approval by the app's human Owner. An assistant never approves its own, also when it acts for an Owner. The decision is in Activity.
17. **Before GA, in spec 039:** root on a machine, credentials from before, the platform's own accounts, and the life of tokens. RP-387 and S14 stay open until they're closed and seen to be.

**After T005,** the same day:

7. **A shorter wait on a dead machine: 60 seconds instead of 300, for eligible apps without files only.** Set on the app's own pods, never for the whole cluster; apps with files stay as they are. Cut-off networks, two copies running at once and real recovery times are
   tested on staging. Where Serendip can't establish that it's safe, the app's owner turns it on.
8. **Most machines off, so nothing moves (RP-393):** in spec 043's default alerts, with apps whose recovery is blocked. Kubernetes' own protection isn't changed.
9. **A machine that refuses apps isn't room for them (RP-395):** with T006.
10. **The gateway's hangs (RP-394) stay with T015** and stay unexplained until then.
11. **Naming an app's health path in the console:** T013 must do it.
12. **The staging administrator's password** is changed before any more signed-in tests, and no secret value goes to a session's log.
