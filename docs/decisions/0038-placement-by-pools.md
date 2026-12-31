# ADR 0038: Work is placed by node pools, with Kubernetes' own admission policies, labels, taints and priorities

Status: Accepted
Date: 2026-12-31 (spec 041 T001, T002)

## Context

Everything of the platform's runs on the first machine, beside the control plane and any app. Spec 041 gives each machine a
pool: control plane, platform, apps, or a named one for apps. Azure's analogue is AKS' system and user node pools.

The platform's services come from charts and operators that don't all have a setting for where they run, and OpenChoreo
makes the apps' pods. T001 tried the ways on the Kubernetes version Serendip installs.

## Decision

- **A machine has one pool, and a label for each pool it takes work from.** A pod must match the label of its pool, and prefers its own pool's
  machines. Lending is that label on the lender, put there only while the borrowing pool has no machine on, and taken away before apps go back.
- **A mutating admission policy adds the pool to a pod** by its namespace, in the API server itself. It fails open: a pod starts without it.
- **What must hold doesn't rest on that policy:**
  - control-plane machines and named pools' machines have a `NoSchedule` taint, a new machine from the moment it joins;
  - an app that asks for a named pool has the selector and the toleration in its own template;
  - with borrowing off, a second, validating policy refuses an app's pod that has no pool. It fails closed, and covers apps only.
- **Only the platform pool ever lends.** Whether a pool borrows from it is a yes or no: on for the apps pool, off for a named pool until a person turns it on. No setting can make the
  control-plane pool or a named pool a lender.
- **Priorities protect the platform:** its services have a priority class above apps', and requests from what was measured. An app never pushes anything out.
  The class comes from the policy, and from the service's own template where Serendip writes it.
- **What runs outside its pool, or without its priority, is reported,** never only logged.
- **Serendip puts both policies back** when they're changed or gone. Kubernetes doesn't check changes to policies with policies, so ADR 0035 can't refuse them: `kubectl` through Serendip does
  (ADR 0039), and an administrator's file on the machine doesn't.
- **Each change is in the audit log:** lending, taking back, restarting an app to go back, and putting a policy back.
- One machine alone is every pool: no label, taint or policy is written for it.

- **The control plane's taint waits** until the platform pool has a machine and nothing with files is on the control-plane machine. The refusing policy is on until then (T004).

## Rejected

- **A preference alone,** as first planned. In T001, 3 of 6 borrowed apps went to a machine kept for a named pool.
- **`failurePolicy: Fail` for everything.** An error in the policy, or a Kubernetes update that changes what it reads, would stop sign-in and secrets from
  starting, at the worst time.
- **`Ignore` for everything.** Isolation would then end without anybody being told.
- **A taint on the platform machines too.** When the policy fails, the platform's own pods would have nowhere to run.
- **A scheduler, a webhook or a policy engine of our own** (Kyverno, Gatekeeper). More to run on a small machine, and one more thing that must be up.
- **Editing each chart's values.** ThunderID's chart has no setting for it, and each new version of each chart would need checking.
- **Always lending.** With the platform machines open all the time, a new version of an app went there while its own machine was free.

## Consequences

- Lending needs Serendip running, since it sets the label. With machine 1 and the apps machine off together, apps wait. Accepted for spec 041.
- An app that asks for another pool moves at its next deploy, because the pool is in its template.
- While the policy fails and borrowing is on, an app may start on a platform machine. It's reported, and it goes back like a borrowed one.
- Pools separate work. They don't make the platform highly available, and nothing says they do.

## Revisit

- When platform services can run twice, or Serendip can run on another machine than the first.
- When Kubernetes versions before 1.36 must be supported: the policy isn't stable there.
- When a pool needs machines added and removed by itself.
