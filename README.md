# bookorbit-reconciler

Declarative configuration for [BookOrbit](https://github.com/bookorbit/bookorbit).
A small static Go binary reads one YAML file and reconciles a running
BookOrbit server to it through its HTTP API. It runs as a sidecar next to
BookOrbit (compose, Kubernetes pod, systemd, ...) and takes an empty server to
a fully configured one with no manual steps.

Validated against BookOrbit **v3.12.0**.

## Quick start

```yaml
server:
  url: http://app:3000
  setupToken: {env: SETUP_BOOTSTRAP_TOKEN}
  admin:
    username: admin
    name: Administrator
    email: admin@example.com
    password: {env: BOOKORBIT_ADMIN_PASSWORD}

libraries:
  - name: Books
    icon: book
    folders: [/books/ebooks]
```

```sh
docker run --rm -v ./config.yml:/config/config.yml:ro \
  -e SETUP_BOOTSTRAP_TOKEN -e BOOKORBIT_ADMIN_PASSWORD \
  bookorbit-reconciler apply
```

Working examples: [`deploy/compose`](deploy/compose) (BookOrbit, Postgres and
the reconciler), [`deploy/kubernetes`](deploy/kubernetes) (a pod with the
reconciler as a sidecar) and [`deploy/example-full.yml`](deploy/example-full.yml)
(every supported section). A JSON Schema for editors is in
[`schema/config.schema.json`](schema/config.schema.json), and
`bookorbit-reconciler schema` prints it.

## Commands

| Command | What it does |
|---|---|
| `validate` | Checks the config file offline. Exit 1 on errors. |
| `plan` | Shows what `apply` would change. Exit 2 when there is drift. Never writes. |
| `apply` | Reconciles once and exits. Exit 1 if any change failed. |
| `run` | Reconciles continuously (container default). |
| `schema` | Prints the JSON Schema of the config file. |
| `healthcheck` | Probes the health listener of a running instance. |

Flags: `-config` (default `$BOOKORBIT_CONFIG` or `/config/config.yml`),
`-prune` / `-no-prune`, `-log-format json|text`, `-health-addr`.

`run` reconciles every `reconciler.interval` (default 5m), immediately on
`SIGHUP`, and re-reads the config file before every cycle, so editing the file
is enough. An invalid edit is logged and the previous config stays in force.
`/healthz` (and `/metrics`, Prometheus text format) are served on
`BOOKORBIT_HEALTH_ADDR` (`:8080` in the image).

## Headless bootstrap

On a server with no users, the reconciler creates the first administrator with
`POST /auth/setup` using the same `SETUP_BOOTSTRAP_TOKEN` the server was
started with, then continues with that session. Give both containers the same
token and it needs nothing else. Setup is atomic server-side, so concurrent or
restarted reconcilers are safe: a 409 is treated as "already set up" and it
logs in instead. `plan` never creates the administrator; it reports
`create server/admin`.

Requirements and guard rails:

- Local password login must be enabled on the server (`DISABLE_LOCAL_AUTH`
  unset). The reconciler checks `login-options` and says so otherwise.
- A failed login is never retried: five failures lock the account for 15
  minutes. In `run` mode the reconciler then sleeps for 16 minutes before
  exiting, so a restart loop cannot keep the account locked.
- The administrator is an ordinary superuser, visible in the UI and in the
  audit log.
- Several settings and the AI admin API refuse API keys, which is why the
  reconciler uses a login session.

## Semantics

**Sections.** A top-level section that is absent from the file is not managed
at all. A section that is present is managed completely.

**Strict.** Within a managed section the file is the whole truth. A field you
leave out is reset to the server default, not left alone. Defaults are not
guessed: `internal/defaults` holds a snapshot captured from a fresh server
(see [Updating](#updating-for-a-new-bookorbit-release)). Nested objects are
merged over their defaults key by key; lists are replaced.

**Prune.** `reconciler.prune` (or `BOOKORBIT_RECONCILER_PRUNE`, or `-prune`) is
a single global switch and is **off by default**. Off: resources that are on
the server but not in the file are listed as `unmanaged` and left alone. On:
they are deleted, always, in every managed section. Resources that exist but
cannot be deleted are reset instead (a library dock is disabled, per-library
overrides are removed). Deletes run after all other changes, in reverse
dependency order, so a library or AI connection is never removed while
something still points at it. Email providers owned by other users are never
touched.

**Adoption.** Resources are matched by name (OIDC providers by slug). An
existing resource with the same name is taken over.

**References.** BookOrbit identifies things by numeric id. Write
`{ref: "library:Books"}`, `{ref: "libraryFolder:Books:/books/ebooks"}` or
`{ref: "aiConnection:local"}` instead; they are resolved after the referenced
section has been applied.

**Secrets.** Any value can be `{env: NAME}` or `{file: /path}`. The `server`
block also reads `BOOKORBIT_URL`, `BOOKORBIT_ADMIN_USERNAME`,
`BOOKORBIT_ADMIN_NAME`, `BOOKORBIT_ADMIN_EMAIL`, `BOOKORBIT_ADMIN_PASSWORD`,
`BOOKORBIT_SETUP_TOKEN` (the last two also as `..._FILE`) and the reconciler
block reads `BOOKORBIT_RECONCILER_PRUNE` / `BOOKORBIT_RECONCILER_INTERVAL`.
Logs redact every secret value.

BookOrbit returns most secrets only as "is set" flags. The reconciler writes a
secret when it creates the resource, whenever the resource changes, when the
server reports none is set, when the value changes in a running process and
once after every start. It cannot detect a secret changed behind its back in
the UI. `plan` lists these as `secret`, which is informational and not drift.

**Ordering.** Sections are applied in dependency order. If a section fails, the
sections that depend on it are skipped.

## What is managed

| Section | Server API |
|---|---|
| `settings.general` | `app-settings` key/value rows (registration, OPDS, upload limit, audit retention, update check, author enrichment) |
| `settings.uploadFilePattern`, `uploadFilePatternFolder`, `downloadFilePattern`, `crossPlatformPathSanitization`, `invitationLifetimeMinutes`, `startingPermissions`, `defaultLibraryAccess`, `apiKeys` | dedicated `app-settings` endpoints |
| `oidcProviders` (with `groupMappings`) | OIDC providers, ordering follows the list |
| `libraries` | libraries and their folders; list order is the display order |
| `email.providers` | SMTP providers, including `isDefault`, `isSystemProvider`, `isShared` |
| `metadata.providers`, `metadata.global`, `metadata.libraries`, `metadata.scoreWeights` | metadata provider keys, field preferences, per-library overrides, score weights |
| `autoFetch.global`, `autoFetch.libraries` | automatic metadata fetch configuration (never runs a fetch) |
| `libraryDock.settings`, `libraryDock.libraries` | Library Dock |
| `ai.connections`, `ai.slots`, `ai.budget`, `ai.features` | AI providers, model slots, budget, feature switches |
| `bookRequests.automation`, `indexerManagers`, `indexers`, `downloadClients` | book request automation and its Prowlarr, indexer and download client configuration |

Not managed: users (BookOrbit creates accounts without passwords, through
invitations or OIDC), external HTTP metadata providers, TTS, custom metadata
fields, fonts and icons, API keys, and everything that is content or per-user
state. Imperative endpoints (scans, metadata runs, migrations) are never
called.

## Updating for a new BookOrbit release

The published server image does not describe request bodies in its OpenAPI
document (the schemas are empty), so the reconciler cannot be generated from
it. It uses the spec for what it does contain, and learns the rest from a
running server:

1. `make spec` boots a pinned server, downloads `/api/docs-json` and stores the
   operations the reconciler uses in `openapi/bookorbit.json`. A unit test
   fails if a used endpoint disappears or is renamed.
2. `make snapshot` boots a fresh server and captures the default of every
   managed field into `internal/defaults/data.go`. Field names come from the
   server itself: it rejects unknown properties, so the capture sends each
   view back and drops whatever is refused. It also regenerates
   `schema/config.schema.json`.
3. `make e2e` runs the full lifecycle against a real server.

Change `BOOKORBIT_IMAGE` (default `ghcr.io/bookorbit/bookorbit:3.12.0`) to
target another release. At run time the reconciler warns when the server's
minor version differs from the snapshot and refuses a different major version
unless `reconciler.allowVersionSkew` is set.

## Development

```sh
make all        # fmt, vet, unit tests, build
make e2e        # needs docker and network access to ghcr.io
make image      # minimal image, runs as 1000:1000
```

The image is built `FROM scratch` (a static binary and the CA bundle, about
11 MB) and runs as `1000:1000`. It needs no writable filesystem, so it works
with `read_only: true`, `cap_drop: [ALL]` and `no-new-privileges`.

Layout: `internal/client` (HTTP session, setup, login, refresh, lockout guard),
`internal/engine` (plan and apply: collections, singletons, per-key maps,
references, ordering), `internal/kinds` (one definition per managed section),
`internal/defaults` (captured snapshot), `internal/schema` (JSON Schema),
`internal/app` (commands, daemon loop, version gate), `internal/fakeserver`
(test double), `e2e` (lifecycle tests against a real server).

## Server behaviour worth knowing

- `GET /app-settings/oidc/providers` returns client secrets in clear text
  (the single-provider endpoint masks them). The reconciler uses this to compare
  them, and will rewrite the secret on every cycle if upstream ever masks it.
- Download clients, indexer managers and indexers must resolve and, unless
  `allowPrivateAddress: true`, be public addresses. The server checks this when
  the resource is created.
- A library that is scanning cannot be deleted; deletes are retried for a
  while.
- Library override fields under `metadata.libraries` must be complete
  (`enabled`, `providers`, `mergeStrategy`), not partial.

## License

AGPL-3.0-only, matching BookOrbit. See [LICENSE](LICENSE).
