# Cobranch: rules for agents

## What Cobranch is

- Cobranch is a product: an all-in-one, opinionated development platform, AI-first, that anyone installs on their own
  Kubernetes cluster with one Helm chart. It ships identity, organizations, Git hosting, CI, delivery, review, issues
  and conversation as one product with one model and one API.
- Cobranch has two faces: cobranch.dev, the open-source product this repository is, which anyone downloads and runs as
  their own installation, and cobranch.app, our own installation of it, sold as a paid self-serve service like
  github.com or gitlab.com. Nothing of the product assumes cobranch.app, as nothing assumes the hub; running
  cobranch.app is work of its own.
- Cobranch is not the Kfirs hub. The hub (`kfirs/infra`, `octomaton`, `tooling`) is one installation assembled by
  hand from GKE, Argo CD, Tekton, Keycloak and Octomaton: Cobranch's precursor, and later its first installation.
  Describe Cobranch as the product; name the hub only as context or as a migration target. Nothing of the product (its
  code, chart, defaults, examples or docs about installing it) assumes the hub, Google Cloud or any other cloud. Only
  this repository's own CI, its releases and its docs publishing run on the hub: the images and the chart are published
  to a public Artifact Registry repository, which the chart's image defaults name and every installation pulls from as
  anyone, wherever it runs.
- Cobranch is a Kfirs project, created by Arik Kfir. The credit may appear anywhere (the README, the product's footer,
  the chart's metadata, a license); keep it wherever it already does.
- An agent is just another actor. No feature treats agents and people differently: whatever a person can do, hold,
  review or be required for, an agent can, and the reverse (the owner, 2026-12-14, after required reviewers could name
  agents but not people). A design or slice that gives one something the other lacks says so and asks first.
- Kubernetes-native and cloud-agnostic: blob storage only through Go Cloud (`gocloud.dev/blob`), PostgreSQL deployed by
  the chart or supplied externally, and the domain, ingress and autoscaling left to the operator.
- The designs are cross-linked pages, diagram-first: sequence, flow, component and boundary diagrams carry each design,
  and prose keeps what a picture can't say (why, rejected options, risks). They live in `docs/cobranch/designs/` as MDX
  pages, and nowhere else: that directory is their one source of truth. Never make a copy of a design as a Claude
  artifact. The [product design](docs/cobranch/designs/product.mdx) links every one: the technical architecture,
  principals and permissions, this repository, the Helm chart, the design system and the rest. A new design is a new
  `.mdx` file there, with its line in `sidebar.js` and its link in the product design. A change keeps the designs it
  touches true, in the same pull request.

## Work

- The house rules apply (https://docs.dev.kfirs.com/CONTRIBUTING.md); this file comes on top of them and wins where
  they conflict.
- Work is tracked in Linear's Cobranch project (https://linear.app/arikkfir/project/cobranch-56ee907dd1af). Large tasks
  run as Linear projects (https://docs.dev.kfirs.com/CONTRIBUTING.md, "Projects"): suggest one to your person and create
  it once they agree; one issue per slice, however many pull requests it takes; slices preferably self-contained and
  deployable on their own; keep the project's status current, with an update at each milestone or significant change.
- Tekton files stay short and composed (https://docs.dev.kfirs.com/CONTRIBUTING.md, "Continuous integration"): a
  PipelineRun references its Pipeline (`pipelineRef`), or its inline `pipelineSpec` its Tasks (`taskRef`), by name,
  each in a file beside it (`<name>.pipeline.yaml`, `<name>.task.yaml`), steps that Tasks share are StepActions
  (`<name>.step.yaml`), and a step names its command or runs a script file of this repository rather than an inline
  script of more than a few lines. A change to a long, inlined file splits what it touches.

## Code

- Go 1.27, one module at the root, `cobranch.dev`.
- One binary, `cmd/cobranch`, with a subcommand per workload, so every workload runs the same build at one version.
  `cmd/cobranch` only coordinates startup and shutdown: signals, telemetry, configuration, wiring. Logic goes into an
  `internal/` package.
- Layers: `internal/services` hold the domain, `internal/adapters` implement its ports (transports, storage, outside
  systems) and `internal/system` the plumbing (configuration, telemetry, build information). Dependencies point inward:
  services never import adapters, and the linter's `depguard` fails the build otherwise.
- Configure with environment variables through `internal/system/config`, whose structs carry
  `github.com/kelseyhightower/envconfig`'s tags; no configuration files, and flags only for what a one-off command acts
  on. A workload reads its variables through the `config.Lookup` it is given, `os.LookupEnv` in the binary, so a test
  passes its own and calls `t.Parallel()` rather than `t.Setenv`.
- SQL lives in `.sql` files and is generated, never written in Go: the schema in `db/migrations/` (goose), the stores'
  queries in `db/queries/` and the seeds' in `db/seeds/queries.sql`, from which sqlc (`sqlc.yaml`, run by
  `go generate ./...`) writes `internal/adapters/postgres/queries` on pgx and `db/seeds/queries` on database/sql. A
  store converts between the generated rows and the domain's types and writes no SQL of its own; the one exception is
  the schema version's read of goose's table, whose name sqlc doesn't know.
- A store reaches the database only through a scope of `DB` (`internal/adapters/postgres/db.go`,
  `docs/cobranch/designs/tenant-isolation.mdx`): `In(orgID)` or `Of(table, id)` for work in one organization,
  `Deferred()` for a transaction that only joins other stores' work, and `Everywhere(why)` for work that spans
  organizations, with its reason. A scope's queries and its `Transact` pin the organization for their transaction. No
  store keeps a pool or calls `queries.New`, and a test fails one that does; the pin's own statements in `db.go` are
  the other SQL written in Go.
- Every table with `org_id` has row-level security policy `organization`, which holds a pinned query to its
  organization's rows (`db/migrations/00064_row_level_security.sql`). A migration that creates a table with `org_id`
  ends with `SELECT isolate_organization('<table>');` (with `true` for a table whose rows without an organization
  every organization reads), and a test fails one that doesn't. The policies sit under the queries' own `org_id`
  filters, which stay.
- A visitor (a caller who holds nothing of their own in the organization, `auth.AsVisitor`) reads as role
  `cobranch_public`, which may only `SELECT`, only from the tables open to visitors, and only their public rows
  (`db/migrations/00096_visitors.sql`, `docs/cobranch/designs/public-access.mdx`). Every table says whether visitors
  read it: a migration that creates one ends with `SELECT open_to_visitors('<table>');` (the rows of public
  repositories, or a condition of its own) or `SELECT close_to_visitors('<table>');`, and a test fails one that does
  neither. Spend, settings, members, credentials, secrets and agents' work stay closed.
- Every table of data people manage (principals, their emails and identities, sessions, roles, grants, organizations,
  their slugs, memberships, invitations, join requests, and each such table a slice adds) carries trigger `audit()` (`db/migrations/00003_audit.sql`), which writes `audit_log` with the
  principal from session variable `cobranch.principal_id`; a new table gets the trigger in its migration, with the
  columns to keep out of the log (a token's hash) as the trigger's arguments. A change a person makes to an audited
  table runs in a store transaction that names them (`Transact`'s actor; the variable is local to the transaction).
  Cobranch's own changes (a migration, a seed, maintenance's expiry sweep, a session's touch) name nobody, and
  transient rows (`sign_in_flows`) aren't audited.
- Every permission check goes through `auth.Authorizer` over the viewer's grants (`internal/services/auth/authorize.go`):
  a service asks `Can` or `Holds`, never reads `grants` itself, and answers `ErrNotFound` where `org.read` fails, so an
  organization the viewer may not see looks like none. The Console's own paths are `orgs.ReservedSlugs`; a new
  Console route goes there first.
- A name says what the thing holds, never how it is used (https://docs.dev.kfirs.com/CONTRIBUTING.md, "Name what it
  holds"). An acronym inside a mixed-case name keeps its capitals, as Go writes them (`actorID`, `commitSHA`, `baseURL`,
  never `actorId`); alone, or leading a name that starts in lower case, it is lower-case (`id`, `urlPath`), and an
  exported Go name keeps its capitals there too (`ID`, `URLPath`). This goes for Go, JavaScript and every name a
  client sees, the REST and GraphQL APIs' fields and parameters, `cobranch.yaml`'s keys and the chart's values. Generated
  code takes its names from its origin (a column, a schema), so a generator's own casing there stays.
- `golangci-lint` runs the house rules' linters (`.golangci.yml`); fix what it reports rather than silence it.

## Tests

- Every change needs table-driven tests. Before finishing, run `go vet ./... && go test -race ./...` and
  `golangci-lint run ./...`; CI runs the same, then builds `cmd/cobranch` and runs `cobranch version`.
- A test that sets up a database or a Git server stack of its own (`postgrestest.Database`, `newStack`) calls
  `t.Parallel()`, and so does each of its subtests that sets up its own; subtests that share their parent's state, or
  depend on each other's order, run in order. Each such setup costs seconds: run in order, they made CI's tests its
  longest step.
- A test that needs Cobranch's schema copies a template database rather than migrate one of its own
  (`postgrestest.FromTemplate`; `schemaDatabase` and `seededDatabase` in `internal/adapters/postgres`, `newStack` in
  `gitserver`): a package migrates once, and each copy takes a tenth of a migration. Only a test that starts from an
  older schema, to test a migration up, migrates a database of its own. A package whose tests copy one runs them
  through `postgrestest.Main` in its `TestMain`.

## Docs

- The design system is the Figma file `ZJVoycorwQStSjh89hnSrK`, the source of truth for how the Console looks, and code
  follows it, never leads (`docs/cobranch/designs/design-system.mdx`, "Design to code"). A visual change (a colour,
  size, radius, text style, shadow, component or screen) is made in Figma first; a value that isn't a token is a Figma
  change, never a CSS one. `web/console/public/assets/tokens.css` is generated from the file's export
  (`web/console/tools/`): never edit it by hand, and a pull request that changes it names the Figma change it carries.
  Each Figma component maps to one class of the Console's component stylesheet, named after it (`Badge/Quiet` is
  `.badge-quiet`); a page composes those classes and writes no component CSS of its own. A page group is done when
  the Console matches its Figma screen at 1440 wide, light and dark, shown side by side in the pull request. Every
  screenshot, there or in any Artifact or page, opens at full size when clicked
  (https://docs.dev.kfirs.com/CONTRIBUTING.md, "Images at full size"). When
  the code needs what the file lacks (a state, an empty or error screen), the file gets it first; a forced divergence
  is said in the pull request and corrected in the file in the same unit of work.
- Cobranch's pages are in `docs/cobranch/`, and nothing publishes them for now: read them here. The designs are in
  `designs/`, MDX pages (`<name>.mdx`) whose components are in `designs/components/` (`index.js` lists
  them; `Flow` and `Sequence` draw a diagram from its data, which `diagrams.js` describes), and walk-throughs of the codebase in `walkthroughs/` (HTML pages that share `walkthrough.css` and
  `walkthrough.js`, which draws their diagrams). A change keeps those it touches true, in the same pull request.
- Pages at `https://docs.dev.kfirs.com/<path>` (other repositories' `docs/`) are behind the hub's sign-in. Read one with
  `curl -fsS https://storage.googleapis.com/arikkfir-docs/.layers/<repository>/<path>`, where `<repository>` is the
  path's first segment when it names a repository (`tooling/designs/pr-reviewer.md` is `tooling`'s) and `docs`
  otherwise (`CONTRIBUTING.md`). Don't clone a repository to read its docs.
