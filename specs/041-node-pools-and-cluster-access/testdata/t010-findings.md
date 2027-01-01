# T010's investigation: getting around Serendip with an Owner's `kubectl` (2027-01-01)

Asked by the user on 2026-12-31 and 2027-01-01 (`spec.md`, decision 4; RP-387; RP-396). **Nothing of T010 is built.**

**How it was tried:** the real platform on a throwaway K3s 1.36.4 cluster with Cilium, with ADR 0035's rules on `enforce`. An account with the rights plan decision 11 describes
(read, create and change everything; no delete, `bind`, `escalate` or `impersonate`) asked the API server directly. The proxy doesn't exist yet, so "the plan refuses it" below is
read from decision 11, not seen. Scripts: `trials/cluster-access/`.

## In short

**Decision 11 as written isn't enough.** It refuses by place (what belongs to no namespace, and the platform's namespaces). Most ways around it are inside an ordinary namespace.
The worst needs one object: a K3s `HelmChart` in the Owner's own namespace gives an account there `cluster-admin`.

**Recommended: turn it around.** Serendip passes on a list of kinds and refuses everything else, Kubernetes' own roles say the same list again, and pods made in people's namespaces
must meet Kubernetes' *baseline* rules. **Only part of that was tried:** see "What was tried, and what is design".

## What was tried, and what is design

- **"Seen"** in the table was done on the cluster, as that account, and the server's answer read. *Dry run* means the API server accepted it with all its admission checks, and nothing was made.
- **"Plan decision 11"** is read from the plan. The proxy isn't built, so none of that column was seen.
- **"With the proposed rules"** is design, except where it says *tried*:
  - *Tried with a role that lists kinds* (rule 2): the token request (1), a role (3) and the `HelmChart` (6) were refused. So were the right to `nodes/proxy` (16) and to read Secrets (15), by asking Kubernetes what the account may do. A Deployment was made.
  - *Tried with the* baseline *label* (rule 3): a pod with the host's files (10), its network and its processes (12) was refused, and a plain pod was made. The account could still take the label off (dry run), so the label needs its own protection.
  - **Not closed by a role list:** the token Secret (2). The trial's refusal proves nothing: `kubectl apply` reads the Secret first, and it was the reading that was refused. Who may create Secrets may create this one, as a role can't see a Secret's type. **It needs an admission rule** (rule 4).

## Each way

| # | The way | Seen | Plan decision 11 | With the proposed rules (design, unless *tried*) |
|---|---|---|---|---|
| 1 | A token for an account they made | **Works.** Asked for 10 years, got 10 years | Allowed | Refused (*tried*) |
| 2 | A Secret that is a token without an end | **Works** | Allowed | Refused by an admission rule (rule 4), not by a role |
| 3 | A role and binding in their namespace, for that account or for another person | **Works,** for rights they hold. More than their own (`delete`, `cluster-admin`, `admin`, `edit`): refused by Kubernetes | Allowed | Refused (*tried*) |
| 4 | That token after the Owner lost their role | **Still works,** straight at the API server. The Owner was refused at the same moment | RP-387 | No such token |
| 5 | The same, cluster-wide | **Works** | Refused | Refused |
| 6 | **K3s' `HelmChart` in their own namespace** | **K3s made an account there and bound it to `cluster-admin`** | **Allowed** | Refused (*tried*) |
| 7 | A token for one of the platform's accounts, `cluster-admin` ones included | **Works** (OpenBao's, Cilium's installer's, the application platform's) | Refused | Refused |
| 8 | A certificate for `system:masters`; approving their own request | Refused by Kubernetes, both. Asking is possible | Refused | Refused |
| 9 | A certificate for sign-in's name from the platform's own authority | *Not tried.* No issuer serves the whole cluster: each one is inside a platform namespace | Refused | Refused |
| 10 | A pod with the host's files, set on the primary by name | **Works.** The administrator's file, **the key of the cluster's certificate authority** and Serendip's own folder can be read | **Allowed** | Refused (*tried*) |
| 11 | The same on the platform's machine | **Works.** The machine's own credential, the agent's folder; with *privileged* also 8 tokens of other pods, and every service's files | **Allowed** | Refused |
| 12 | The host's network and processes | **Works.** The API server and the machine's kubelet answer on the inside address. Google's metadata answered 404: the machine had no account | **Allowed** | Refused (*tried*) |
| 13 | Such a pod in an app's own namespace, or the app's Deployment changed to one | **Works** (dry run). The platform would put the Deployment back, after it ran | **Allowed** | Refused |
| 14 | The API from inside a workload, as the account of ways 1 to 3 | **Works.** The platform's Secrets too, but only through the cluster-wide binding of way 5 | Its own namespace follows from 3; the rest is refused, as 5 is | The account has no rights |
| 15 | Reading Secrets | **Works,** everywhere. Some are tokens and certificates | A Reader can't; nothing is said about an Owner | Refused (*the right was asked about, not the request*) |
| 16 | The kubelet through the API server (`nodes/proxy`), which counts as reading | **Works:** it listed every pod on the machine. Running a command that way was answered 400, so not shown to work, nor shown to be impossible | **Allowed, for a Reader too** | Refused (*the right was asked about, not the request*) |
| 17 | A shell counted as reading | Refused by Kubernetes 1.36 | | Refused |
| 18 | **A gateway route for sign-in's own name** from their namespace | **Accepted by the gateway:** paths under sign-in's name would go to their app, which could show a false sign-in page | **Allowed** | Refused |
| 19 | A Service that takes any outside address (`externalIPs`) | **Works** | **Allowed** | Refused |
| 20 | A workflow of the build system in their namespace | Accepted (dry run) | **Allowed** | Refused |
| 21 | The application platform's own objects | **Refused** by ADR 0035's rules | Refused | Refused |
| 22 | Taking the protection away | Kubernetes would allow it | Refused | Refused |
| 23 | OpenBao's port from their pod | Closed by its network policy | | The same |

**Lasting access without a credential:** a workload goes on running after its Owner is blocked. With the proposed rules it has no rights at the API server, and the host is out of its reach. It can still do what any app can.

## Compared with AKS

- **AKS has the same hole, and says so.** Its *RBAC Writer* can't see or change roles, but may read Secrets and run pods as any account of the namespace, so it can take that account's rights
  ([Microsoft](https://learn.microsoft.com/en-us/azure/aks/manage-azure-rbac)). Its *Reader* is kept from Secrets for this reason.
- **AKS' answer to the administrator's file** is to turn local accounts off, and to change the cluster's certificates afterwards ([Microsoft](https://learn.microsoft.com/en-us/azure/aks/manage-local-accounts-managed-azure-ad)).
  Here nobody gets that file; it stays on the machine, for root.
- **The pod rules** are an add-on there (Azure Policy). Here they'd be on from the start.
- So the proposal is stricter than AKS' *Writer*, close to it in daily use.

## Proposed rules

1. **A list of what's passed on; the rest is refused.**
   - *Read:* pods, their logs and events, Deployments and the other workloads, Services, ConfigMaps, volumes' claims, network policies, autoscalers, and the cluster's Nodes, namespaces and storage classes. Never Secrets, never `…/proxy`.
   - *Create and change,* outside the platform's namespaces: workloads, Services (`ClusterIP` only, no `externalIPs`), ConfigMaps, Secrets (of ordinary types, written and never read), claims, network policies, autoscalers, accounts without rights; and making a namespace.
   - *Shell and port-forward:* as decided, with the password from the last 5 minutes.
2. **The same list as a Kubernetes role** for the people Serendip speaks for. A mistake in Serendip's check then isn't enough.
3. **Pods in people's namespaces meet Kubernetes' *baseline* level:** not privileged, none of the host's files, network or processes. Serendip sets the label on each namespace outside the platform's own, and puts it back; `kubectl` can't change a namespace.
   The app running there passes *baseline* as it is. *Restricted* it wouldn't pass: that's for spec 039 to weigh.
4. **What a role can't tell apart, an admission rule refuses,** for the people Serendip speaks for: a Secret that is an account's token (`kubernetes.io/service-account-token`), a pod that picks a machine by name or tolerates the control plane's taint, and a Service with outside addresses or a port on the machines.
5. **Names on the gateway** come from Serendip only: routes aren't on the list.
6. **Workloads keep their own rights:** Serendip gives workload identities as today, and nothing here changes them.

## Acceptance tests proposed for T010

- Each row above, through the real proxy **and** again straight at the API server as the person (rules 2 to 4, without the proxy): refused, with the place in Serendip that does it.
- After a block: nothing the Owner could have made lets them in. Every account, token Secret, binding and certificate request outside the platform's namespaces is listed before and after an hour of trying: no new one with rights.
- A Deployment, a restart, scaling to one or more, a log, a rollback, a shell and a port-forward still work. So does every app, workload identity, build and backup after the label is on.
- A pod's default account gets nothing from the API server. (Not seen here: the trial's tool couldn't do the API server's TLS.)
- The kubelet's `exec` through `nodes/proxy`, with a client that speaks it, is refused.

## What it costs

- **Operators and Helm charts that bring roles can't be installed with this `kubectl`.** They need a Serendip package, or root on the machine (break-glass). Many charts do bring roles.
- **Reading a Secret's value** is done in Serendip, which checks and records it.
- **A program outside the cluster** can't be given a Kubernetes account this way. It gets an API key of Serendip's.
- **Workload identities:** no change. **Size:** about what T010 was, as a list is simpler than finding each exception. The label on namespaces and its repair are new (small).

## What's left for spec 039 (it blocks GA)

- **Root on a machine** has the administrator's file, which no block ends. Changing it after somebody with root leaves isn't built.
- **Credentials from before:** finding and showing every account, token and binding that isn't the platform's, made by any way, and removing them by an Approval.
- **The platform's own accounts:** the application platform's controller and two more have wide rights. Narrowing them is a study of its own.
- **A limit on tokens' life** for the whole cluster, which is a setting of the API server and restarts it.

So with these rules RP-387 is closed for what goes **through Serendip's `kubectl`**, and stays open for the machines.

## `recovery: fast` and the owner's consent

- **Today:** a role that may write a Component may set it, an assistant included. Only the tools' text asks for the owner's yes.
- **The server can enforce it.** It knows an assistant's session and an agent from a person (`Principal.Guarded`), as it does for machines' pools. What's missing is a check of this one field wherever a Component is written: create, change, and a template.
- **Three ways:**
  - **a. Refuse** it for an assistant, naming the command a person runs. Smallest. The person does it themselves.
  - **b. An Approval** (`setRecovery`), as for moving a machine: the assistant asks, and a person who is Owner of the Component decides, with the risk (it runs twice while its machine is cut off) in the text. Recorded with who agreed. *Recommended:* it's the consent asked for, kept as evidence.
  - **c. Leave it,** as text.
- **Turning it off** stays free for everyone: it takes a risk away.
- **A person** with the Contributor role may set it today. Recommended: leave that, since they can deploy any change to the app.
- **Size:** a small task of its own, not part of the proxy.

## Decisions for the user

1. The list instead of decision 11's exceptions (rules 1 and 2), knowing that charts with roles can't be installed through it.
2. *Baseline* pod rules on every namespace outside the platform's (rules 3 and 4), apps' included.
3. Owners don't read Secrets with `kubectl` (rule 1).
4. `recovery: fast` for assistants: **b**, **a** or **c**.
5. The four items above stay with spec 039, and go on blocking GA.
