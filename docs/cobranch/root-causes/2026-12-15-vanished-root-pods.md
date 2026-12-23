# Deliveries fail with "its pod vanished" while nothing else touched their pods

**Status**: 🟢 fixed by the pull request that adds this page · **Seen in**: the controller, cobranch.app, two replicas · **Since**: [ENG-359](https://linear.app/arikkfir/issue/ENG-359), roots as a graph · **Issue**: [ENG-432](https://linear.app/arikkfir/issue/ENG-432)

## 🎯 TL;DR

A delivery whose roots take longer to step than the controller's two-minute lease was stepped by both controller replicas at once. The replica that started late re-started roots the other had just started, and starting a root whose pod was already there deleted that pod and its Secret, so those roots failed with "its pod vanished", "container render exited 143" or "container cobranch-checkout exited 1".

## 🧭 How it's meant to work

```mermaid
sequenceDiagram
  participant A as Controller A
  participant DB as Database
  participant B as Controller B
  participant K as Job namespace
  A->>DB: HoldRoots, lease until now + 2m
  A->>K: settle each running root, apply each render in turn
  A->>K: start the next roots' pods
  A->>DB: ReleaseRoots
  B->>DB: HoldRoots, the lease is free again
```

Every few seconds each replica's Follow steps every rendering delivery: it holds the delivery for a lease, settles the roots whose pods ended (applying a Kubernetes root's render at once), starts the roots whose dependencies all succeeded, and lets go. The lease is meant to keep a delivery to one controller at a time ([roots as a graph](../designs/delivery-reconciliation.mdx)).

## 💥 Root cause

Three defects together:

1. **The lease lapsed while its step still worked.** `runRoots` (`internal/services/deliverer/roots.go`) held the delivery for `JOBS_LEASE` (2 minutes) and never renewed it, while one step applies the renders of every root that just rendered, one after another. With many Kubernetes roots done at once, a step outlived its lease, and the other replica held the delivery and stepped it from what the database said then.
2. **A step started roots from what it read when it began.** `startRoot` started a root's pod first and then marked the root running, unconditionally, so the late step started roots the other replica had already started.
3. **Starting a root whose pod was there deleted it.** `start` (`internal/adapters/jobcluster/pod.go`) treats a pod already there as one left by an earlier attempt: it deletes the pod and its Secret, and fails. That is right for a run, whose earlier pod may hold an older token, and wrong for a root, which runs once.

Besides, `ReleaseDeliveryRoots` (`db/queries/deliverer.sql`) let go of the delivery whoever held it, so the first replica, ending its overlong step, freed the delivery the second one was working.

## 🔍 Evidence

| Claim | Evidence | Status |
|-------|----------|--------|
| Cobranch, not the cluster, deleted the pods | Kubelet events in the organization's job namespace show `Killing` and `secret "render-…" not found` for delivery 42 at 22:21:09Z and delivery 43 at 22:26:16–19Z; no eviction, preemption or node event | ✅ |
| The controller deleted them on starting their roots again | Controller `cobranch-controller-…-w2pps` at 8b3df7e logged at 22:21:10.69Z, for roots keycloak-server, tekton, grafana-dependencies and oauth2-proxy-dependencies of delivery 42: `Following failed … starting the pod of delivery …'s root keycloak-server: pod render-… from an earlier attempt was still there; it is removed, and starts again`; at 22:26:19.45Z the same for eight roots of delivery 43 | ✅ |
| The late step had outlived its lease | Delivery 42's roots gateway-api, ci-tenants, kfirs-jobs, keycloak-operator, tekton-operator, reloader, nats-dependencies and cert-manager ended one after another from 22:19:08Z to 22:21:08Z, as one step applied their renders in turn | ✅ |
| The other replica had started those roots as the lease lapsed | keycloak-server, tekton, grafana-dependencies and oauth2-proxy-dependencies started at 22:21:06–07Z, about two minutes after that step began, and four seconds before the first replica's log line; the other replica logged no error | ✅ |
| Delivery 40's root keycloak failed the same way | `FailedMount … object "render-…" not registered` at 22:06:31Z: its Secret was deleted under it; no controller log of that minute was kept | 🟡 |
| No newer delivery replaced 42 or 43 | Delivery 42 failed with no push near 22:21; 43 was its retry, and push 44 queued 34 s before 43's pods went. A delivery a newer one replaces ends `cancelled`, "superseded by #N" | ✅ |

## 🌍 Blast radius

Every installation that runs more than one controller replica, as cobranch.app does, on any delivery whose step outlives the lease: in practice an environment with many roots whose renders come in together. It failed kfirs/infra's deliveries 40, 42 and 43 on 2026-12-15; a retry or the next push delivered the same commits. A Helm root killed this way mid-upgrade leaves its release `pending`, which failed the next delivery's Helm root for up to the release's `timeout`.

## 🩺 Still on `main`?

🟢 No, with the pull request that adds this page:

- a step keeps its lease, renewing it every quarter of the lease, and stops once another controller holds the delivery; it lets go only of its own lease, and the delivery's own apply keeps its lease the same way;
- a root is marked running before its pod starts, only while it waits and its delivery renders, so a late step leaves it; a pod the quota refuses, or that fails to start, puts it back to waiting;
- a pod already there for a root is kept, with its Secret made only when it is missing;
- a Helm root's pod is told when the release's earlier roots last reached the cluster, and takes over a revision they left pending once that time, past the cluster route's check interval, has passed; the route cuts a request whose root it can't check, as it does one whose root ended ([Helm releases](../designs/delivery.mdx#helm-releases)).

## 📊 Confidence

High for deliveries 42 and 43: the controller's own log names each pod it deleted. Medium for delivery 40, whose controller log was gone.

## 🏁 Outcome

Fixed under [ENG-432](https://linear.app/arikkfir/issue/ENG-432). A teardown holds its delivery the same way, under a lease it doesn't renew, but each of its steps starts one pod or deletes one root's objects, well within the lease.
