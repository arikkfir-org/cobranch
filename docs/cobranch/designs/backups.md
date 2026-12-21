# Cobranch backups

**Status**: Agreed 2026-12-15 · [ENG-420](https://linear.app/arikkfir/issue/ENG-420) · A subcommand and a CronJob of the
chart; no new server

Cobranch backs up a whole installation on a schedule, into an object store of the operator's choice: a cloud's bucket
or a directory, named by a Go Cloud URL. Each backup is a folder named for when it started, holding the database's dump
(every repository with it, while packs live in the database) and, when the object store is a bucket or a directory, a
copy of its objects. A manifest written last marks a backup complete. Restoring is done by hand with `pg_restore`.

## Scope

How an operator gets a copy of everything a Cobranch installation keeps, outside it, and gets the installation back from
that copy ([ENG-420](https://linear.app/arikkfir/issue/ENG-420)). Until now the chart's README only told operators to run
`pg_dump` themselves, and a bucket that held packs, logs and uploads had to be backed up apart, to the same moment
([Git object storage](git-object-storage.md#backup-and-restore)).

- **In scope:** the `backup` subcommand, the chart's CronJob that runs it, what a backup holds, how to restore one.
- **Out of scope:** a restore command (restoring is a documented manual procedure: the owner's choice, 2026-12-15);
  deleting old backups (the store's lifecycle rules do it); the secrets key, which a backup never holds.

## What a backup holds

```mermaid
flowchart LR
  subgraph Installation
    pg[(PostgreSQL<br/>rows, refs, large objects)]
    store[(Object store<br/>bucket or directory, if set)]
  end
  job[CronJob backup<br/>cobranch backup]
  subgraph Backups["backup.url"]
    folder["2026-12-15T03-00-00Z/"]
    dump[database.dump]
    objects["objects/&lt;key&gt;"]
    manifest[backup.json, written last]
  end
  pg -- pg_dump, one snapshot --> job
  store -- every object, checked --> job
  job --> dump
  job --> objects
  job --> manifest
  folder --- dump
  folder --- objects
  folder --- manifest
```

| Key in the folder | Holds | When |
| --- | --- | --- |
| `database.dump` | `pg_dump --format=custom` of the whole database: every table and its rows, the schema's version, and the large objects, so every repository's packs while they live in the database (the default). The last day's events (`recent_events`) leave their rows out: ordered by their transactions' IDs, which mean nothing to the server a backup is restored into, they would reach clients as new, so a restored database starts with none and its clients' cursors are cut short | Always |
| `objects/<key>` | Each object of the object store under its own key: packs, runs' logs and artifacts, uploads | Only when `blob.url` names a bucket or a directory, or objects move from one (`blob.moveFromURL`) |
| `backup.json` | The manifest: Cobranch's version, when the backup started and finished, the dump's size, and how many objects and bytes it copied | Last, once everything else is written |

- **A folder without `backup.json` is a backup that didn't finish.** A run that fails cancels the object it was writing
  and writes no manifest; a retry writes a folder of its own.
- **The database first, then the objects.** The dump is one snapshot. Packs are immutable and the database lists only
  packs already stored, so every pack the dump lists is in the store when the copy runs; maintenance deletes a pack only
  a day after nothing lists it. Objects added after the snapshot are copied too, harmlessly.
- **Each object is checked**: its size against the listing's, and its MD5, where the store keeps one, by the target on
  upload. The first object that fails fails the backup.

## The chart

```mermaid
sequenceDiagram
  participant K as CronJob backup
  participant P as PostgreSQL
  participant S as Object store
  participant B as backup.url
  K->>P: pg_dump --format=custom
  P-->>B: database.dump (streamed)
  opt blob.url is a bucket or a directory
    K->>S: list and read every object
    S-->>B: objects/<key>
  end
  K->>B: backup.json
```

| Value | Default | Meaning |
| --- | --- | --- |
| `backup.url` | empty: no backups | Where backups go: `gs://…`, `s3://…?region=…`, `azblob://…`, or `file:///…` on `backup.volume` |
| `backup.schedule` | `0 3 * * *` | When, as a cron schedule |
| `backup.activeDeadlineSeconds` | `21600` | How long a backup may take before it fails |
| `backup.serviceAccount.annotations` | none | The backup's own ServiceAccount, `<fullname>-backup`, bound to the cloud's workload identity |
| `backup.envFromSecret` | none | A Secret of credentials for the target's driver; `blob.envFromSecret` joins it when the backup copies the object store |
| `backup.volume`, `backup.mountPath` | none, `/var/lib/cobranch/backups` | The volume of a `file://` target, which must last |

- **Its own identity.** The backup runs as ServiceAccount `<fullname>-backup`, which needs to create objects in the
  target and, when the object store is a bucket, to read that bucket. Nothing else runs as it.
- **pg_dump comes with the image,** of the bundled PostgreSQL's major version (18). An external database of a newer
  major version needs a newer image; pg_dump dumps older servers.
- **It reaches the database as the servers do** (libpq's variables, or `externalDatabase`'s URL), and the bundled
  database's NetworkPolicy admits it.
- **Apart from what it backs up.** The chart and the subcommand refuse a target in the database, in the object store's
  bucket (whatever the prefix) or in its directory: each backup would copy the ones before it.
- **Old backups:** Cobranch deletes none. Give the target a lifecycle rule that deletes objects at the age you keep
  backups for.

## Restoring an installation

```mermaid
flowchart TD
  a[Pick the newest folder with backup.json] --> b[Stop the release's workloads, or install into a new namespace with them scaled to 0]
  b --> c[Create an empty database, and roles cobranch_tenant and cobranch_public NOLOGIN, granted to Cobranch's role]
  c --> d[pg_restore --no-owner --exit-on-error --single-transaction as Cobranch's role]
  d --> e{blob.url a bucket or a directory?}
  e -- yes --> f[Copy objects/ back into the store, keys unchanged]
  e -- no --> g[Start Cobranch with the same secrets key and a version at least the manifest's]
  f --> g
```

1. **Pick a complete backup:** the newest folder that holds `backup.json`.
2. **Stop Cobranch** (scale every workload to 0), or restore into a new installation before it starts.
3. **Prepare the database:** an empty database, with roles `cobranch_tenant` and `cobranch_public` (`NOLOGIN`) granted
   to the role Cobranch connects as. They exist already on the server the backup came from; a new server needs them
   made, as the migrations would.
4. **Restore the dump as the role Cobranch connects as**, so that it owns the tables and the large objects, which only
   their owner may delete:
   `pg_restore --no-owner --exit-on-error --single-transaction --dbname=<database URL> database.dump`.
5. **Copy the objects back**, when the installation keeps them in a bucket or a directory: every object under
   `objects/` to the same key in the store, with the cloud's own tool (`gcloud storage cp -r`, `aws s3 cp --recursive`,
   `azcopy`) or `cp -r`.
6. **Start Cobranch with the same secrets key** and a version no older than the manifest's. Its migrate Job brings the
   schema forward if the version is newer; the Git servers fill their caches from the restored store.

A test backs up a database of Cobranch's schema whose packs are large objects, restores it this way into an empty
database, and reads the packs and the schema's version back.

## Security

- **A backup holds everything but the secrets key**, so anyone who can read the target can read every repository, row
  and log: keep the target private and its readers few. Secrets stay sealed in it.
- **The secrets key is kept apart.** A restore with another key leaves every organization's and repository's secret,
  and every identity provider's client secret, in place but unopenable: until someone enters them again, the jobs that
  need them fail. Keep a copy of the key outside the cluster.
- **The backup can only add.** Its identity needs to create objects in the target, never to delete them, so a stolen
  backup identity can't erase old backups; lifecycle rules delete them.

## Risks

- **A backup's size is the database's,** packs included, each day: size the target and its lifecycle rule for it.
- **pg_dump holds a snapshot for the backup's length,** which keeps PostgreSQL from vacuuming rows changed meanwhile.
  It runs at a quiet hour by default.
- **An external database newer than the image's pg_dump** fails the backup with pg_dump's version error, which the
  Job's log shows.

## Decisions

| Choice | Why | Rejected |
| --- | --- | --- |
| `pg_dump` of the whole database, in its custom format | One consistent snapshot of rows and large objects, restored by a tool every operator has | A physical backup or volume snapshot: needs the server's own access and a matching server, and isn't portable across clouds |
| One folder per backup, named for its start, with a manifest last | Listing shows backups oldest first, and a half-written one is told apart without reading it | One rolling copy: a failure would ruin the only backup |
| Any Go Cloud URL as the target | The same object stores Cobranch already speaks for its packs | A cloud's own backup service: ties the product to a cloud |
| No restore command | The owner's choice, 2026-12-15: `pg_restore` and the cloud's copy tool restore it, documented and tested | A `cobranch restore` subcommand |
| No retention in Cobranch | Every object store has lifecycle rules, and the backup's identity then never needs to delete | Deleting old backups in the CronJob: would need delete rights on the backups it protects |
| Its own ServiceAccount | Least privilege: only it writes backups | The servers' ServiceAccount: would let every server write and read backups |

## Open questions

None.
