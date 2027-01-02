# Using `kubectl` through Serendip

A person with a role at the whole platform can use `kubectl` through Serendip. Serendip checks each request, passes it on in that person's name, and writes each change in Activity. Setting it up with one command (`serendip kubeconfig`) comes with spec 041's T011.

It does what's on a list. Everything else is refused, with a sentence that says where Serendip does it (ADR 0040).

## Who may do what

| What | Role, at the whole platform |
|---|---|
| Look: pods, Deployments, StatefulSets, DaemonSets, Jobs, Services, claims, events, machines, namespaces, usage (`top`) | Reader |
| Look at ConfigMaps, outside the platform's namespaces | Reader |
| Read an app's logs | a role that reads logs, such as Contributor or Log Reader |
| Read the platform's own logs | Owner |
| Create and change pods, Deployments, StatefulSets, Jobs, CronJobs, Services, ConfigMaps, claims, autoscalers and network policies, outside the platform's namespaces | Owner |
| Create a namespace | Owner |
| Restart an app; delete a pod that its controller makes again | Owner |
| `exec`, `attach`, `port-forward` | Owner, and the password in the last 5 minutes. `exec` and `attach` also need an environment that allows terminals |

An AI assistant, an agent and an API key get none of it, whoever they act for.

## What's refused

| You want to | Do this instead |
|---|---|
| Read or write a Secret | `serendip secrets …`. No role reads Secrets with `kubectl`, Owner included |
| Delete something, or scale it to zero | Delete it in Serendip: it takes an Approval |
| Give a pod a Secret, a service account or a machine it didn't have | Set it on the app in Serendip |
| Make roles, bindings, service accounts, tokens or certificates | Access, API keys and workload identities in Serendip |
| Change machines: `cordon`, `drain`, `taint`, `label node` | `serendip node …` |
| Change a route or an Ingress | The app's ports in Serendip |
| Install a Helm chart that brings roles, or an operator | A Serendip package, or root on the machine |
| Change something in the platform's namespaces, or what Serendip made beside an app | Serendip |
| Run a pod with the host's network, files or processes, or privileged | It doesn't meet the pod rules below |

`kubectl cordon` prints the refusal but ends as if it had worked. That's `kubectl`'s doing.

## Rules for pods

Every namespace outside the platform's has Kubernetes' *baseline* level.

- **A new one** has it from its first moment.
- **One that was there** gets it only if what's in it passes. Otherwise it's left alone, and Settings, Protection names it and what doesn't pass. `kubectl` changes nothing in it until then.
- **Nobody can take it away with `kubectl`.** Only the cluster's administrator (root on a machine) can name another level, and Serendip puts *baseline* back once nothing there fails it (RP-408).
- **They hold on *report* too.** That setting is about changes to the platform's own objects only.
- Settings, Protection also lists the namespaces that would pass the stricter *restricted* level.

## When it only reads

`kubectl` changes nothing while one of these isn't so. Settings, Protection says which.

- The cluster refuses changes to the platform's objects (the protection is on *enforce*).
- The cluster has the rules for `kubectl`. They need Kubernetes 1.36.
- Serendip isn't paused after a restore.
- The namespace has the pod rules.

## What Activity says

Who, when, what they did, on which object, and **which fields** they wrote. Never the values, but for the number of copies. YAML and `kubectl`'s binary form (`create namespace`) are written down without the fields. If the entry can't be written, the change isn't made. A shell or a port-forward has an entry when it starts and one when it ends, but not what was typed.

## What ends it

- Blocking a person, signing them out everywhere or taking their role away ends what they have open within 30 seconds, and every new request at once.
- A shell, a port-forward, a watch or a followed log ends after 60 minutes in any case. `kubectl` starts most watches again by itself.
- **That's their access through Serendip.** A credential that somebody made in the cluster by another way (root on a machine, or before this version) goes on working until it's removed there. Spec 039 closes that (RP-387).
