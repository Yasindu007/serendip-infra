# Plan: spec 041, Node pools and cluster access

Status: Approved by the user, 2026-12-30. Decisions 3, 6 and 12 as T001 changed them approved 2026-12-31 (`testdata/t001-results.md`), with ten
requirements of the user's: decisions 2, 3, 6, 9, 11 and 12 are extended for them, and 13 to 16 are new.

## Approach in one paragraph

Each Node gets a pool, kept as a label in Kubernetes. A Kubernetes admission policy adds the pool to every pod as it's made, so nothing
installed needs changing. The topology planner learns to promote workers and to move platform services. `kubectl` talks to Serendip's own
address; Serendip checks the person on each request and passes it on under their name. No new dependency.

## Decisions

1. **Three pools and named ones.** `NodePool` is a resource; the control-plane, platform and apps pools are built in. A Node names exactly
   one. On an update, existing workers become apps machines. One machine alone is in all three, and nothing is written for it.
2. **Placement by a MutatingAdmissionPolicy** (stable in the Kubernetes we install, 1.36). ThunderID's chart has no setting for it, so chart
   values alone can't do it. It sets the pool, a preference and the priority by namespace, never on DaemonSets. If the policy fails, pods still start
   (`failurePolicy: Ignore`), and what must hold anyway doesn't rest on it (decision 13). Not chosen: a scheduler of our own, or editing each release.
   Control-plane machines get a `NoSchedule` taint once a cluster has machines in the other pools, so apps never land there; what must run there
   tolerates it. A cluster of one machine gets no taint. Serendip puts the policy back when it's changed or gone; `kubectl` through Serendip refuses to touch it (decision 11).
3. **Borrowing is a label on the lender** *(changed by T001)*. Each machine has a label for every pool it takes work from. A pod must match it, and prefers its own
   pool's machines. Serendip puts a borrowing pool's label on the platform machines only while that pool has no machine on, and takes it away before apps go
   back. Not a preference alone, as first planned: borrowed apps then also went to machines of a named pool. Pods with a volume are bound to its machine by the volume.
   **Only the platform pool ever lends.** `borrows` is a yes or no on a pool for apps: on for the built-in one, off for a named pool until a person turns it on. So no setting can make
   the control-plane pool or a named pool a lender.
4. **Going back overlaps.** A reconciler sees a pool's machine well for 10 minutes and restarts its borrowed apps, one at a time, with one
   copy more and none fewer. If the new copy isn't ready in time, the old one stays and the app says so. A machine that failed
   three times in an hour waits until it has been well for an hour.
5. **Ready means the port answers.** Serendip adds a readiness check to each app's port, and a short wait before a copy stops, so requests
   end first. An app can name a health path. An app already running gets both at its next deploy, never by a restart of ours.
   **As built in T005** (2026-12-31), where it's more exact than decisions 4 and 5:
    - **Which apps go back by themselves:** those with a check and the short wait, without a volume, deployed by Serendip. The others say what they need: a deploy, or an open port or health path.
    - **The check is on the first port open to the outside,** or on any app's first port once it names a health path. An app with neither has no check, because the platform makes a background worker name a port too.
    - **Every machine of the pool that's on must be steady,** since a new copy may land on any. Cordon one to leave it out.
    - Each new copy has 8 minutes. Then the app is put back as it was, says so (`BackInPool`), and is tried again after an hour. A deploy meanwhile is never undone.
    - A machine's failures are counted from its own Ready changes, also when one was over before a pass looked.
6. **Two copies.** Kubernetes' own spreading does it (`topologySpreadConstraints`, never a hard rule, so a full or missing machine doesn't stop a copy). `replicas` exists on a Deployment; what's new is the default (2 for a production app made while two apps machines are
   ready, without a volume) and spreading over machines, counting only copies of the same version *(added by T001)*. Apps that exist keep theirs; the console suggests it. The form says that an app keeping
   sign-ins in memory or running timed jobs should stay at one.
7. **What a failure does is said** on the app's page, when making a production app, on Home and in the alert. One function in `core`
   works it out, so the console, the CLI and assistants say the same.
8. **Promotion.** The topology plan can already promote a joined worker, by draining and reinstalling it. What's missing is proposing it without
   a new machine at the door (RP-198), and promoting two. The steps: backup, datastore, machine 2, then 3, each checked. One Approval for all.
   It stops at the first failure and says how to go on. A worker with a volume on its own disk isn't promoted: the plan names the volume.

   **As built in T008** (2027-01-01), where it's more exact:
    - The machine promoted last is emptied **before** there's a second member, also in the older plan for a machine that asks to join. So nothing can hold the plan up while losing either of two members stops the API.
    - No machine is taken out, and none joins, unless every member is Ready, the cluster shows no others, and the primary sees a leader and every peer.
    - Who is promoted: the strongest of the built-in pool with the most machines left, the Platform pool first on a tie. Five machines give 3, 1 and 1; seven give 3, 2 and 2. Not one that's cordoned, in a named pool, or has a volume's only copy.
    - After a stop a new plan is proposed, which again waits for a person. It goes on from what the cluster shows, and finishes the machine left halfway first. On a datastore that's replicated already it starts with a snapshot of it.
    - While it's unfinished, that machine counts against what the control plane survives.
    - A demotion installs a machine again too, so it keeps to the same rule about volumes.
9. **Moving platform services** to the platform pool: a platform backup, then one at a time stop, copy the volume, start, check. The old
   volume is kept until the user confirms. Serendip and the gateway stay on machine 1. A person asks for it on the platform pool; it's a plan
   like the promotion, with one Approval that lists every service and its interruption. Deleting the old volumes is a second Approval.
   Each platform service has requests for memory and processor from what was measured, so it's promised its share before any app borrows (decision 14).
   **As built (T009):**
   - Serendip proposes the plan itself once it's possible, as it does the others; the person's part is the Approval. It isn't offered before platform backups and their recovery kit are there.
   - All services go to one machine of the pool, also with two: each runs once, so spreading them would only add a machine whose loss stops something.
   - The copy goes through Serendip over the API server's connections, so no port is opened between machines, and every file is compared on both sides (SHA-256, owner, mode, time).
   - A switch that Serendip didn't see end is finished from the cluster's own record before OpenBao or ThunderID are set up, so neither can start as a new one.
   - The old volumes' deletion is a plan of its own, offered only when nothing is left to move.
10. **`kubectl` through Serendip.** `serendip kubeconfig` writes a context whose address is Serendip's and whose credential is
    `serendip` itself. Serendip checks the token, the block list and the role on each request, then forwards with impersonation. Chosen over OIDC at the
    API server, which would skip Approvals, Activity and a prompt block. It costs this: no Serendip, no such `kubectl`. This is an API handler
    that changes the cluster, which the constitution keeps for reconcilers: ADR 0039 states the exception, as ADR 0036 did for terminals. The
    record in Activity is written first; no record, no write. Open watches and shells are checked again every 30 s, and end when the person is
    blocked or loses the role.
11. **Rights.** Reader at `/`: read, without Secrets. Owner at `/`: create and change, still under ADR 0035's protection, which must be on
    `enforce`: an updated install still on `report` gets reading only, and is told why. Also refused for everyone: any write to what Serendip itself keeps in the cluster, which ADR 0035's rules don't cover: everything that belongs to no namespace
    (Nodes, so no draining by a taint; priority classes, admission policies and webhooks, cluster roles, definitions, storage classes, volumes), except making a namespace; and everything in the platform's own namespaces. So a person changes apps' objects and their own, nothing of the platform's. Refused, because the constitution asks for an
    Approval even from people: deleting anything but a pod that its controller replaces, scaling to zero by any verb, evicting, draining, and
    impersonation. The refusal names where to do it in Serendip. Restarting a
    Deployment, scaling to one or more, editing, applying, logs and rolling back all work (the user asked, 2026-12-30). A shell or a port-forward needs a password from the last 5 minutes. Assistants
    and Workload Identities: nothing.
12. **The gateway goes around a machine that died** *(new, from T001)*. It gives up connecting after 1 s, tries another copy only when no connection was made, and leaves
    out a copy that failed twice for 30 s. Without it, half of a two-copy app's requests fail for about 50 s; with it, 6 and 25 requests in all.
    **Never sent twice:** the only condition is Envoy's `connect-failure`, whatever the method, `GET` included. Not `5xx`, `reset`, `gateway-error` or a timeout for each try: after a
    connection, nobody can know what the app did. **Leaving out must not punish an app's own errors:** the gateway's setting counts 5xx answers too, so it's used only for
    apps with two or more copies, and T006 finds the number an app that answers 500 by itself doesn't reach, or drops this half and keeps the other.
    The values are from a cluster without Cilium: they're a start, and staging decides them (T005, T006, T015).
    **As built in T006** (2027-01-01), where it's more exact than decisions 6, 7 and 12:
    - **No copy is left out.** That half is dropped, as this decision allows: kgateway can't count failed connections apart from an app's own 500s. Eight retries on a copy picked afresh do as well (8 failures in 1,300, against 59 with three).
      Envoy's own limit of three retries at once per app had to go up, or it turned most of them away.
    - **Saying one copy is possible everywhere a Deployment is made** (T007): by hand, in a promotion (`replicas`, the first time only) and from a template.
    - **Two copies only for an app that's open to the outside or names a health path.** The plan said "without a volume". Every app names a port, so a background worker can't be told from a service, and two workers may do the same work twice.
    - **The 60 seconds are a choice per app** (`recovery: fast` on a Component), never given by Serendip: what makes two copies at once safe can't be read from an app (`spec.md`, decision 7). Measured: RP-396.
    - **Copies that ended on one machine are spread again** after ten minutes, one app at a time, and only those deployed since T006: an update restarts nothing.
    - **What a failure does** knows the machine with the gateway and the last of Kubernetes' control plane: there "another copy goes on" would be false for visitors, and "starts on another machine" for everyone.
    The gateway's and OpenChoreo's controllers never run on an apps machine. The gateway's is on the primary, beside the gateway: they stop together. OpenChoreo's may run in the platform pool or on the primary,
    and prefers the pool, so either machine can be off.
13. **What fails open, and what doesn't** *(the user, 2026-12-31)*. A failed policy may cost a preference, never an isolation, and it's never silent:

    | What must hold | What holds it | If the placement policy fails or is gone |
    |---|---|---|
    | Nothing but the control plane's own on its machines | A `NoSchedule` taint | Holds |
    | A named pool's machines run only its work | A `NoSchedule` taint with the pool's name | Holds: a pod without the pool's toleration can't land there |
    | An app that asks for a named pool runs only there | The selector and the toleration are in the app's own template, not added on the way | Holds |
    | Apps stay off the platform machines while borrowing is off | A second, validating policy that **refuses** an app's pod without its pool (`failurePolicy: Fail`), only while `borrows` is off | Holds: the app waits, and its page says why |
    | Apps go to the apps pool while borrowing is on | The placement policy (`Ignore`) | May start on a platform machine: reported |
    | A platform service outranks borrowed apps (decision 14) | The priority class, from the policy; in the service's own template where Serendip writes it | A pod started meanwhile may lack it: reported, and corrected at its next start |
    | The gateway's and OpenChoreo's controllers aren't on an apps machine (decision 12) | A required rule in their own templates (the primary; the platform pool or the primary), there only once machines have pools | Holds |
    | A new machine takes no work before it's in its pool | It joins with its taint, given to K3s at the join, and an apps machine without one | Holds |

    Both policies are read back on each pass, so one that's missing or changed is put back within a minute. They aren't protected by ADR 0035: Kubernetes doesn't check changes to policies with policies. Whoever has the
    machine's own administrator file can change them, and until the next pass the change holds. A pod outside its pool, or without its priority, is found on the same pass and shown on
    the Nodes page and in readiness, with an alert when it lasts 10 minutes. The validating policy never covers platform services: a mistake in it can't stop sign-in or secrets.
14. **Borrowed apps can't starve the platform** *(the user, 2026-12-31)*. Two Kubernetes priority classes: `serendip-platform` for the platform's services, below Kubernetes' own
    system classes, and `serendip-apps`, which never pushes anything out. A platform service that doesn't fit takes the place of borrowed apps, never the other way. Every app has
    requests and limits already (OpenChoreo's type), so one can't take the machine's memory. A platform pod without requests fails a test.
    **As built in T004** (2026-12-31), where it's more exact than decisions 2, 13 and 14:
    - The control plane's taint goes on once the platform pool has a machine and nothing on that control-plane machine has a volume: a service with its files there couldn't start again behind it (T009 moves them first).
      It also stays off while a volume in use isn't tied to one machine (RP-390).
      Until then the validating policy is on, whatever `borrows` says, so apps stay off. With no platform machine at all, the platform's services run beside the control plane, which lends nothing.
    - Work with a volume has a label of its own (`keeps-<pool>`), so it never borrows. A named pool's work starts on that pool's machines only, wherever its files are. So an app isn't given a pool its files aren't in: what runs is left as it is, and its page says why. A machine that holds files can't be moved into a named pool, nor out of one. Replicated storage is refused in named pools until T009 (RP-390).
    - The priority class comes from the policy only, not from a service's own template: Kubernetes refuses a pod whose class is gone.
    - Kubernetes before 1.36 has no such policy: named pools still hold, the control plane isn't closed, and readiness says so.
    - Built images could be pulled on the registry's machine only. Each other machine now has a relay to it, on the machine's own address only; one machine has none.
    - The alert is a rule a person adds (`placementHealth`), like the ones for backups and certificates.
15. **Three things called availability are kept apart** *(the user, 2026-12-31)*: **Kubernetes control plane** (members, how many may fail), **apps** (each app: copies and machines) and
    **platform** (sign-in, secrets, Serendip, the gateway: one copy each in this spec). They're the layers `GET /v1/availability` has since spec 031. No page, alert or document says "high availability" or
    "HA" without saying which. Three control-plane members never make the other two look better.
16. **Machine 1 is a limit accepted for this spec, not a design to keep** *(the user, 2026-12-31)*: Serendip, the gateway and so borrowing need it. Nothing built here may assume it for good: which
    machine has them is read from the Node's `primary` mark, never from a name or a number.

17. **No second identity for a person** *(the user, 2026-12-31)*. Four kinds of identity are kept apart: people (signed in through the Identity capability), workload identities Serendip manages, the platform's own, and Kubernetes' service accounts.
    Workloads keep what they're rightly given, whoever made them; a person can't make or borrow a stronger identity to go around a check, an Approval or a block. How is open: the investigation (`tasks.md`, T010) brings the rules to the user
    **before T010 is built**. It looks at existing means first: Kubernetes' roles, admission policies, ADR 0035's protection and Serendip's authorization. A shell's destructive use inside its own app is accepted.
18. **`kubectl` from a list** *(the user, 2027-01-01)*: ADR 0040, which replaces decision 11's rights. The same table makes Serendip's check, Kubernetes' roles and the docs. Reading needs Reader at `/`, logs a role with logs there, changing Owner there, and logs of the platform's own pods Owner too.
19. **An assistant's `recovery: fast`** is an Approval (`fastRecovery`) on the Component, decided by a person who is Owner of it. Turning it off needs none, and a person who may change the app sets it directly, as before.

## Interfaces and types

- `core/resource/nodepool.go`: `NodePool` (`role`, `borrows`), and `NodeSpec.Pool`.
- `core/topology`: promotion and move steps; what a lost machine stops.
- `core/reconcile/poolreturn.go`: decision 4.
- `core/reconcile`, beside `NodeCluster`: `Placement` (apply the policy, label and taint Nodes, read where work runs) and `ClusterAccess`
  (forward one request as a person). `core/` imports no provider package.
- `providers/compute/kubernetes`: both of them. `providers/application/openchoreo`: readiness, spreading, copies.
- `api/cluster_access.go`: the proxy. `cmd/serendip/kubeconfig.go`: the command and the credential helper.
- One migration for pools, one for the app settings.

## Risks

- **While machines are lent, the preference is only that:** an app may stay on the lender until it goes back. The Nodes page shows it.
- **Lending needs Serendip running,** as it sets the label. With machine 1 and the apps machine off together, apps wait.
- **App to app:** a few requests on connections kept open can fail when the called app is replaced, unless it finishes them when told to stop. The docs say so.
- **OpenChoreo owns the Deployments.** Readiness, spreading and restarts must go through what it renders, or it puts them back. T001 tries this first.
  Seen on staging, 2026-12-30: a restart by `kubectl` isn't refused or undone, and one request in 40 failed (503) while it ran, with no readiness check.
- **Two members for some minutes** during promotion: losing either then stops Kubernetes. Said before the Approval.
- **An Owner can make a Kubernetes credential** that outlives their role (a service account's token, a role binding). Not accepted by the user as it is (2026-12-31): decision 17. What T010 can't close is RP-387 and S14, which block GA. Until then, blocking somebody ends
  their access *through Serendip*, and every text says it that way, never "access to the cluster is revoked".
- **Long watches** through Serendip cost memory for each open `kubectl`. Measured in T001: 280 KiB each. At most 50 open streams, 10 a person.
- **One processor and 4 GB** on staging's machines 6 and 7: fine for test apps.

## Not done here

Two copies of sign-in, secrets or Serendip; replicated storage for them; autoscaling as a feature of Serendip (staging's is a script);
OIDC at the API server; `kubectl` for one project.
