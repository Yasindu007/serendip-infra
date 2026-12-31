# ADR 0039: `kubectl` goes through Serendip, for people only, and Serendip checks each request

Status: Accepted. Of the two gaps against constitution 5 below, the user accepted the shell and not the credentials (2026-12-31): T010 waits for an investigation and the rules it proposes.
Date: 2026-12-31 (spec 041 T001, T002)

## Context

`kubectl` works on the first machine only, as root, with every right. Nobody sees who ran what, and a person's roles in Serendip
don't count. People need it: to look closer than the console does, and to use the tools built on it. Azure's analogue is `az aks get-credentials` with Entra ID
sign-in and Azure RBAC for Kubernetes.

Constitution 3 forbids an API handler that changes infrastructure directly. Constitution 5 gives AI no `kubectl`, and asks for an
Approval for every destructive operation, even a person's.

## Decision

- **Serendip is the address `kubectl` uses.** `serendip kubeconfig` writes a context whose credential is the `serendip` command itself, signed in like the CLI. No
  administrator's file leaves the server, and nothing is opened to the internet.
- **Each request is checked:** the token, the block list, the role at `/`. Then it's passed to the API server under the person's own name (impersonation), so
  Kubernetes' roles and ADR 0035's rules apply to it too.
- **The reading of constitution 3** (approved with the spec): a person's change through `kubectl` is allowed as an exception, because what may be changed isn't Serendip's desired state.
  Serendip refuses the rest: ADR 0035's rules cover the apps' platform objects (on `enforce`; an install still on `report` gives reading only), and this proxy refuses every write to what belongs to no
  namespace (Nodes, priority classes, admission policies and webhooks, cluster roles, definitions, storage), except making a namespace, and to everything in the platform's namespaces.
- **Constitution 5's Approvals can't be gone around by a request.** Refused for everyone, an Owner included: deleting anything but a pod that its controller replaces, scaling to zero by any verb, evicting,
  draining (by a taint too), and acting as somebody else. The refusal says where Serendip does it, with its Approval.
- **Two gaps against constitution 5 remain, and are named:** a shell in an app can delete that app's files, and a credential or a workload somebody makes can do at the API server what the proxy
  refuses (RP-387). **The user, 2026-12-31:** the first is accepted, inside that app's container only, with the checks, the entry in Activity and the end of the session kept. The second isn't: what existing means can close is closed in spec 041, and the rest blocks GA.
- **People only.** Not an assistant's session, an API key or a workload identity, whoever they act for. A program on the person's own PC that runs `kubectl` as them can't be told apart from
  them, an assistant included: the guide says so, and what's refused stays refused for it.
- **Written down first.** The entry in Activity is made before the change is passed on. No entry, no change.
  It has who, from where (`kubectl`), the request ID, the verb and object, the decision that allowed it, and what changed, without any Secret's value. A shell's or port-forward's entry has its
  start, end and target; what was typed isn't recorded, as for the console's terminals.
- **Bounded:** open watches, shells and port-forwards are looked at again every 30 s and end when the person is blocked or loses the role. At most 50 open, 10 a person: T001
  measured 280 KiB for each. A shell or a port-forward needs the password from the last 5 minutes.
- Standard library only: `net/http/httputil` passes shells and port-forwards on, in both ways `kubectl` does them (T001).

## Rejected

- **Sign-in at the API server itself (OIDC).** Approvals, Activity and a prompt block would all be skipped, and a token would work until it runs out.
- **A certificate or kubeconfig for each person.** Kubernetes can't revoke a certificate.
- **Teleport, Pinniped or another proxy.** One more service to run, with its own people and roles.
- **Reading only.** The user chose that Owners can change things (2026-12-30).

## Consequences

- When Serendip is off, so is this `kubectl`. `serendipd break-glass` on the machine stays.
- **Ending access through Serendip isn't ending access to the cluster.** An Owner can make a credential that the API server takes without Serendip: a service account's token,
  a certificate, a role binding. Blocking the Owner doesn't remove it (RP-387). The console, the CLI and the docs say so, until spec 039 closes it (S14).
- A changed object of an app's is put back by the platform, like any direct change.

## Revisit

- In spec 039, for RP-387.
- When people need it for one project: the platform's namespaces would have to be shown by project.
- When Serendip can run twice.
