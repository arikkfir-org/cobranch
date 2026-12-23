# An environment reads in sync for minutes after objects it delivered are deleted

**Status**: 🟢 a look is 16 times faster, with [ENG-459](https://linear.app/arikkfir/issue/ENG-459) · **Seen in**: the controller's drift look, cobranch.app, environment `production` of `kfirs/infra` · **Since**: drift looks by dry run, [ENG-356](https://linear.app/arikkfir/issue/ENG-356) · **Issue**: [ENG-458](https://linear.app/arikkfir/issue/ENG-458)

## 🎯 TL;DR

The drift look did not miss the deletion. On 2026-12-18 another tool deleted nine objects of an environment at 07:53:23Z, and the next look found all nine missing. That look started at 07:56:36Z but took almost five minutes, so the environment still read "in sync" until 08:01:27Z. The resync it queued put the objects back by 08:05:42Z.

## 🧭 How it's meant to work

```mermaid
sequenceDiagram
  autonumber
  participant S as Controller's schedule
  participant DB as Database
  participant K as Kubernetes API
  S->>DB: find environments not looked at for driftInterval (10m)
  S->>DB: write observedAt = now
  loop each object of the last render
    S->>K: read it, to check who owns it
  end
  loop each object of the last render
    S->>K: read it, and stop here if it is missing
    S->>K: dry-run apply, and compare
  end
  S->>DB: differences found: queue a resync, which turns the environment out of sync
```

Every minute, the controller's schedule finds the environments that are due a look. It writes `observedAt` for each, and then looks at them one after another. A look reads every object of the environment's last render, and compares it with a dry-run apply. An object it cannot find is "missing". When anything differs, the look queues a resync, which applies the render again ([drift and resync](../designs/delivery.mdx)).

## 💥 Root cause

Nothing in the look is wrong. Two things made it seem so:

1. **A look is slow.** The controller's Kubernetes client has no request rate of its own, so client-go's default applies: 5 requests a second, in bursts of 10 (`cluster.New`, `internal/adapters/cluster/cluster.go`). A look makes three requests for each object: one read in `ownership` (`check.go`), then one read and one dry-run apply in `difference` (`drift.go`). The environment holds 557 objects, so one look takes about five minutes.
2. **`observedAt` is written before the look runs.** `scheduleEnvironment` (`internal/adapters/postgres/deliveries.go`) writes it when it schedules the look. The environment's sync state changes only when the look ends. So for five minutes the environment shows a fresh `observedAt` beside its old state. The API describes `observedAt` as "when the controller last compared its cluster with its render", which reads as a finished comparison.

## 🔍 Evidence

```mermaid
sequenceDiagram
  autonumber
  participant A as Argo CD
  participant C as Cobranch controller
  participant K as Kubernetes API
  C->>K: 07:47:42 to 07:51:14, look A compares, the nine objects are there
  A->>K: 07:53:23, delete the nine objects
  Note over C: 07:56:36, look B is scheduled. observedAt is written. The state still reads in sync.
  C->>K: 07:57:57 to 08:01:27, look B compares, the nine objects are missing
  Note over C: 08:01:27, look B queues resync 64. The state reads out of sync.
  C->>K: 08:05:01 to 08:05:42, resync 64 recreates the nine objects
```

| Claim | Evidence | Status |
|-------|----------|--------|
| Argo CD deleted the nine objects at 07:53:23Z | Audit log: `clusterroles.delete` of `admin-http-routes` and `validatingadmissionpolicies.delete` of the four `cobranch-environments-*` policies at 07:53:23Z, by `system:serviceaccount:argocd:argocd-application-controller` | ✅ |
| Look B started after the deletion | The environment's `observedAt` was 07:56:36Z, and it stayed so until resync 64 was queued | ✅ |
| Look B found all nine missing and queued a resync | Resync 64, trigger `drift`, queued at 08:01:27Z, reason `drift: ClusterRole/admin-http-routes is missing; ValidatingAdmissionPolicy/cobranch-environments-issuers is missing; …; and 4 more` | ✅ |
| Look B took almost five minutes | Audit log: the controller's dry-run applies ran from 07:57:57Z to 08:01:27Z, one object every 0.4 s, and none touched the nine objects. Look A's ran from 07:47:42Z to 07:51:14Z and touched the nine at 07:49:06Z to 07:50:27Z | ✅ |
| The client's default rate sets the pace | `cluster.New` builds the client from a `rest.Config` that sets no `QPS` or `Burst`; two requests 0.2 s apart for each object is 5 a second | ✅ |
| The resync put all nine back | ClusterRole `admin-http-routes` created at 08:05:01Z; the four policies at 08:05:39Z, their bindings at 08:05:41Z to 08:05:42Z | ✅ |
| The look handles a deleted cluster-scoped object | `TestDrift` deletes a ClusterRole as well as a Deployment, and the look names both missing. This pull request adds the ClusterRole | ✅ |

## 🌍 Blast radius

Every environment that Cobranch keeps in sync, on every installation. There, a deleted object comes back within the drift interval plus one look, plus the resync. Three kinds of environment never put it back on their own. A paused environment and one in error get no look at all. A look at an environment in dry mode records the drift, and its delivery applies nothing. A look takes about half a second for each object, so a large environment waits longest: here it took 12 minutes from deletion to recreation. The schedule looks at due environments one after another, and runs in the same loop that starts and follows deliveries (`Run`, `internal/adapters/controller/controller.go`). So while one replica looks at a large environment, that replica starts and follows no delivery. The other replica still does.

## 🩺 Still on `main`?

🟢 No, with the pull request of [ENG-459](https://linear.app/arikkfir/issue/ENG-459), which updates this page:

- The cluster's client makes up to 50 requests a second, in bursts of 100, unless its configuration sets a rate (`withRate`, `cluster.go`).
- A look keeps what `ownership` read of each object and compares the dry run with it. The dry run answers with the object's current resource version. When that version is newer than the read, the object changed after it, and the look reads the object again (`difference`, `drift.go`).

A look at 500 unchanged objects, against a test API server at the controller's settings:

| Measure  | Before     | After |
|----------|------------|-------|
| Requests | 1,502      | 1,002 |
| Time     | 4 min 58 s | 18 s  |

`observedAt` is still written when the look is scheduled. A look now ends within seconds of that time, so the two no longer disagree for long.

## 📊 Confidence

High. The times come from the cluster's audit log and Cobranch's own records. The read phase of look B is not in the audit log, which keeps no reads, so its length (about 80 seconds) is inferred from when the dry-run applies began.

## 🏁 Outcome

[ENG-458](https://linear.app/arikkfir/issue/ENG-458) closed with this page and the test. The owner then chose to make looks faster: [ENG-459](https://linear.app/arikkfir/issue/ENG-459).
