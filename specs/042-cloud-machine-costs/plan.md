# Plan: spec 042, What cloud machines cost

Status: Draft, 2026-12-30. Waits for the user's approval, with `tasks.md`.

## Approach in one paragraph

An expense gets a fourth way to count: by a meter, so an amount for each hour a machine is on, each month of its disk, or each GB it received. The
cost collector learns whether a machine was on, and fills the hours it missed from the machine's own record of when it ran. Amounts are still
worked out when somebody asks, never stored. The cloud's bill, once entered and accepted, replaces the sum of a period and is spread the way
Serendip had worked it out. No new Go dependency and no new loop.

## Found while planning (2026-12-30)

- **Google's price list isn't open.** Without a key it answers 403. A key is free, made in Google's console, and can be limited to that one list.
- **The list is large:** 33,740 prices, 45 MB in 7 pages, 20 s. It can't be asked for one region, so it's read page by page and never held whole.
- **It has the right prices.** Built from its parts for Singapore, staging's three types come to $0.0827, $0.1172 and $0.0521 an hour, and the disk to $0.11
  a GB a month: what `staging.sh` uses. The network gateway's prices are in another of Google's lists.
- **A stopped machine counts as on today.** The sample takes every Node Kubernetes knows, ready or not.
- **Serendip runs on the machine that stops last.** With staging off about 18 hours a day, "not known" would cover most of a week, and criterion 5
  couldn't pass. Decision 3 is the answer.

## Decisions

1. **A metered expense.** `Expense` gets the type `metered`, with `unit` (`hour`, `month` or `gib`) and `machines`: which Nodes it covers, each from a day and
   perhaps until one. One price covers many machines. No machines means it belongs to the cluster and is shared cost: a gateway, an address.
   `hour` counts while the machine is on, or always if it's shared; `month` counts always; `gib` counts what the machines received. The rules for history stay: a
   price in effect isn't changed but ended, and a new one starts. Not chosen: a resource of its own, which would need its own page, rights and totals.
2. **On, off or not known, per machine and hour.** The sample keeps whether each Node was ready. Each hour's row, and the day's it becomes after 35 days,
   gets the seconds on and the seconds off; what's left is not known. A machine that doesn't answer Kubernetes counts as off. One that hangs is still charged by the
   cloud, and the bill shows it. Hours from before the update stay not known.
3. **Missed hours are read from the machine, not guessed.** A machine keeps a list of its starts and stops (systemd's journal). After a gap its agent sends the list, and
   those hours become on or off. Without a journal, only the last start is known, and what was before it stays not known. Hours nobody can tell are
   shown with the most they could have cost. This adds to the spec's item 2, which had only the samples.
4. **Off isn't unobserved.** A new line on the Costs page, *Machines that are off*, holds the disks' cost in those hours. No app is charged for them.
5. **Received GB** come from the kubelet of each machine, read with the sample, and only while a `gib` price exists: an install without one reads nothing more. A counter that
   went back starts from 0. The page says it's an upper limit.
6. **Which machine is it.** The agent looks at the machine's maker in its firmware. Only on Google's does it ask the address Google gives every machine for
   its type, zone, and whether it's a cheaper one that may be stopped (spot). No other network sees that request. Kept in the Node's status.
7. **Prices are proposed, then saved by a person.** `PriceSource` is an interface in `core`; Google's is its first provider. It gets the types and
   regions, and answers with amounts, the parts they're made of and the list's date. A type it doesn't know gets no price. Typing a price in is
   the way without it. ADR 0040.
8. **Google's key is given for one fetch and not kept.** It's in the request's body, and never in the store, a log or Activity. Prices change seldom, so
   pasting it again now and then costs less than one more secret to look after.
9. **The bill is a resource,** `CloudBill`: first and last day, the total, and the credit used if any. Two can't overlap. Beside it stands Serendip's sum of all metered expenses,
   by machine, disk, shared and downloads, with the hours not known. It ends two days ago at the latest.
10. **Accepting it** (`applied`) makes the period cost exactly the bill: each part gets its share, the rounding goes to the last. A period in which Serendip worked
    out nothing becomes shared cost. Undone by the same switch. Every figure carries `workedOut` or `bill`, never a mix without saying so.
11. **One cloud account.** All metered expenses count toward the bill and the credit. Two clouds in one cluster aren't told apart; a field for it can come later.
12. **The credit** is in `InsightsSettings`: amount, first day, end date. Left is the amount less the metered cost since the first day, and the pace is the last 7
    days'. The budgets' hourly pass checks it, and warns once when it ends or runs out within 14 days, and once when it's used up, through the same channels.
13. **Another currency** is up to five rates in `InsightsSettings`, each with its date. The API converts when asked (`?currency=LKR`) and returns the rate and date with the
    figures, so the console, the CLI and assistants say the same. Nothing converted is stored.
14. **Who.** An Owner at `/` sees and changes all of it. People at a project go on seeing their own cost, now with better prices, and none of the prices, bills or credit.
    Assistants read what their person may and write nothing, as spec 030 has it. Deleting a price or a bill needs an Approval, like an expense today.

## Interfaces and types

- `core/cost/metered.go`: the unit, a pure function from a price and a machine's hours to an amount, the bill's spreading, the credit's forecast.
- `core/cost/analysis`: metered amounts, the off line, the hours not known, bills.
- `core/resource`: `ExpenseSpec.Unit` and `.Machines`; `cloudbill.go`; `NodeStatus.Cloud`; the credit and the rates in `InsightsSettings`.
- `core/reconcile`: `NodeSample.Ready` and `.ReceivedBytes`; `costgaps.go` for decision 3; `PriceSource`.
- `providers/pricing/googlecloud`: the price list. `core/` imports nothing of it (constitution 1 and 2).
- `agent/discover/cloud.go`, `agent/run`: the machine's type, its starts and stops.
- API: `POST /v1/costs/prices` (proposes, saves nothing), `/v1/cloudbills`, `?currency=` on the costs routes.
- One migration: seconds on and off and bytes received on the hour's and day's machine rows.

## Risks

- **Google may rename its prices.** The type is matched to the list's text, as it has no better key. No match means no price, never a near one.
- **The journal may be short.** A machine that keeps none, or little, leaves hours not known. T001 measures staging's.
- **Downloads are an upper limit,** and could be far above on a cluster whose machines talk much. The bill comparison shows it.
- **Two specs at once.** 041 also changes Nodes, the agent and migrations. Each has its branch; the one merged second takes the next migration number.
- **A full week for criterion 5** needs a week of staging after T004 is on it, so acceptance can't come sooner.
- **An answer over a year** now looks at every machine and hour for meters. Measured against today's in T012.

## Not done here

Reading the bill from Google by itself; other clouds' price lists; discounts; several cloud accounts; traffic by app; rates fetched by Serendip;
turning machines on or off.
