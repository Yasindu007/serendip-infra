# Spec 043: Default alerts for the platform

Status: **Draft.** The user approved the change and the requirements below on 2026-12-31. The defaults and the open questions still need their yes before a plan. Its own epic is opened then.

Order: a small change of its own. It isn't part of spec 041 and doesn't hold up T005. When it's built is an open question below.

Azure analogue: **Azure Monitor's recommended alert rules**, and Service Health's own alerts. Action groups are the notification channels.

## Problem

Serendip can already tell when placement, backups or certificates need somebody (`placementHealth`, `backupHealth`, `certificateHealth`), but a person has to add each rule. An install where nobody did says nothing outside the console.
A built-in rule exists today only for an optional package, and goes with it (spec 024 plan decision 4). These three belong to no package.

## Requirements (the user, 2026-12-31)

1. **Made by Serendip,** and shown in the console as managed by the system.
2. **People with the right to** can turn each on and off, silence it for a time, and choose its channels, and its threshold where that makes sense.
3. **It can't be deleted** through ordinary use. Its defaults can be restored.
4. **Upgrades keep** what people changed, what's turned off, the channels, and every rule people made.
5. **Finding and telling are separate.** A serious condition is always found and shown; messages go out only by the channels and choices set.
6. **Existing installs:** no second rule beside one a person made, no second message, no burst at the upgrade. What happens is written down, and people are told.
7. **Made once however often it runs,** in the audit log, on the alerting there is. No second alerting engine.
8. **Borrowing isn't a fault.** A machine lent for a time must not at once be a critical incident; work in the wrong place is something else.
9. **Severities, thresholds, recovery messages, deduplication and suppression** are reviewed for all three. Anything that changes behaviour much goes to the user before it's built.
10. **Its own criteria and tests,** apart from spec 041.
11. **Recovery that's blocked** (added by the user, 2026-12-31; RP-393): the cluster moves no app because most machines are off, and an app that can't start again after its machine failed. Said, never worked around: Kubernetes' own protection stays as it is.

The three of requirement 1 stay as approved: placement, backups and certificates, owned by the platform.

## What to settle before the plan

- **Defaults for each of the three:** severity, how long before it fires, whether it says when it's over. Today `placementHealth` counts only work without its pool or priority, or rules that couldn't be put back, for 10 minutes. Borrowing never counts.
- **"Found but not told" when a rule is turned off** (requirement 5): does turning off stop the finding too, as it does for every rule today, or only the messages?
- **An install that already has such a rule:** keep the person's, and make the default turned off, or not at all? A default found firing at the upgrade: shown in the console, with no message for what was already so?
- **An install without any channel:** where the console says so.
- **When:** beside spec 041, or after it.
