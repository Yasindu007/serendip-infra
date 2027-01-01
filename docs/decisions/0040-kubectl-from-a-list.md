# ADR 0040: `kubectl` passes what's on a list, checked in three places, and never a Secret

Status: Accepted by the user, 2027-01-01. Changes ADR 0039's rights; the rest of 0039 stands.
Date: 2027-01-01 (spec 041 T010)

## Context

ADR 0039 let an Owner create and change everything, except what belongs to no namespace and what's in the platform's. The investigation it asked for
(`specs/041-node-pools-and-cluster-access/testdata/t010-findings.md`) found most ways around Serendip inside an ordinary namespace: one K3s `HelmChart` object gives `cluster-admin`, one pod can read the machine's files, and a token can outlive its maker by 10 years.

## Decision

- **A list, and nothing else.** API group, resource, subresource, verb and where: `providers/compute/kubernetes/accesslist.go`. What isn't on it is refused, a kind that a package adds later included.
- **Three checks, each enough for what it can see:**
  1. *Serendip* decides each request from the list and the person's role, before anything reaches the API server.
  2. *Kubernetes' roles* hold the same list, made from the same table. Serendip asks in the name of the person, with the group for that one kind of request only.
  3. *Admission rules* in the API server see what the first two can't: the object as it would be stored, whichever verb wrote it. They refuse a scale to zero, a pod that picks its machine, and so on.
- **Nobody reads or writes a Secret with `kubectl`,** Owners included: Serendip's own way has the check and the record. Nor can a workload made with `kubectl` be given a Secret, a service account, or a token that it didn't have.
  An app keeps the ones it has when its image or settings are changed this way.
- **An account's token Secret** (`kubernetes.io/service-account-token`) is refused by admission in every namespace outside the platform's, whoever asks, but for the cluster's administrator and Serendip.
- **The platform's own things are protected wherever they are:** its namespaces, and in an app's namespace everything the platform made but the workload itself. Routes, certificates and roles aren't on the list, so the platform's names can't be taken.
- **Pods outside the platform's namespaces meet Kubernetes' *baseline* level.** A new namespace has it from its first moment, set by the API server itself. One that was there is checked first: if something in it wouldn't pass, it's left as it is and named to the Owner, and `kubectl` changes nothing in it.
  `kubectl` can't change a namespace, and no controller can take the level away.
- **Serendip's own limits hold here too:** logs need a role that reads logs, a shell needs the Environment to allow terminals, and both a shell and a port-forward need the password from the last 5 minutes.
- **Writing needs all of it in force.** While the protection is on `report`, or a rule is missing, `kubectl` only reads.

## Rejected

- **The list in Serendip alone.** One mistake in reading a path would be enough.
- **Admission rules alone.** Kubernetes doesn't ask them about reading.
- **Refusing by exception,** as ADR 0039 did. The findings are the ways it missed.
- **Kyverno or Gatekeeper,** as in ADR 0035: a webhook and more memory for what the API server does itself.
- ***Restricted* for everyone.** An ordinary image that runs as root doesn't pass it. It's reported for each namespace, for the day it can be asked for.

## Consequences

- **A Helm chart or operator that brings roles can't be installed with this `kubectl`.** Accepted by the user. It needs a Serendip package, or root on the machine.
- **What it doesn't cover** is spec 039's, and blocks GA (RP-387, S14): root on a machine, credentials made before, the platform's own accounts, and the life of tokens.
- An Owner who changes an app's image can still have that image read the Secrets the app has. That's so in Serendip too, where it's a deploy.

## Revisit

- When somebody needs a kind that isn't on the list: add it with its tests, or say where Serendip does it.
- When most images pass *restricted*.
