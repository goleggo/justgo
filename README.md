# JustGo CLI - Go Scaffolding & Code Generation Tool

JustGo is a lightweight, interactive command-line interface (CLI) tool designed to accelerate Go development. It structures projects using clean architecture patterns, integrates database connection pooling with automatic dependency injection (auto-wiring), auto-scaffolds Docker deployment contexts, sets up out-of-the-box observability libraries, and provides granular layer-by-layer domain code generation.

---

## Key Features

1. **Clean Architecture Layout Scaffolding**: Builds folder trees (`cmd/`, `internal/`, `pkg/`, `deployments/`, etc.) dynamically using a stack-based layout parser.
2. **Router Choice Support**: Choose between **Gin**, **Fiber v3**, or the **Standard Library** (`net/http`) ServeMux during configuration.
3. **Database Integration & Auto-Wiring (`sqlc`)**: Scaffold PostgreSQL (default), MySQL, or SQLite connections automatically, generating `sqlc.yaml`, DDL schemas, and query templates. Constructor functions (`Init`) and generated repositories are automatically wired with `*sql.DB` parameters when database scaffolding is active.
4. **Configuration Binder**: Configures `.env` loaders using `godotenv` to safely bind parameters (including database URL and observability credentials) to type-safe Go structs.
5. **Observability Stack (`goleggo/observer`)**: Integrate `github.com/goleggo/observer@v0.1.4` out of the box to set up slog structured logging, OpenTelemetry tracing, and middleware (such as Gin logger handlers) with minimal manual configuration.
6. **Graceful Shutdown**: Signal listeners (`SIGINT`/`SIGTERM`) shut down HTTP routing servers and database pools sequentially, waiting up to 5 seconds for active requests to finish.
7. **Bounded Code Generation**: Generate whole domain packages, individual architecture layers, or append specific route endpoints dynamically to files.
8. **Automated Mock Generation (`mockgen`)**: Generates mock structures under a dedicated `mocks/` folder for usecases and repositories automatically. Integrates native `//go:generate` directives and maps a `make mock` target in the `Makefile` to allow on-demand mock regeneration.
9. **Modular Monolith (Hexagonal) Architecture**: An alternative project blueprint, selectable during `justgo new`, that splits the app into isolated bounded-context modules (`modules/<name>/`) communicating through Ports & Adapters, with an experimental command to extract a module into its own standalone microservice. See [Modular Monolith (Hexagonal) Architecture](#modular-monolith-hexagonal-architecture) below.
10. **Server-Rendered UI (templ + htmx + Tailwind)**: An orthogonal toggle (Standard Clean Architecture only) that scaffolds a single-binary server-rendered UI — [templ](https://templ.guide) components, vendored [htmx](https://htmx.org), and a standalone Tailwind CSS build — alongside the existing JSON API. See [Server-Rendered UI (templ + htmx + Tailwind)](#server-rendered-ui-templ--htmx--tailwind) below.

---

## Installation & Compilation

To build the `justgo` CLI executable, compile the source files locally:

```bash
cd justgo
go build -o justgo main.go
```

Place the compiled binary in your local environment path (like `~/bin` or `/usr/local/bin`) to run it globally.

---

## Usage Guide

### 1. Scaffold a New Project
Run the `new` command inside any directory:

```bash
./justgo new
```
This prompts you interactively for:
*   Project Name
*   Go Version (auto-detects system's installed Go version)
*   Router (Gin, Fiber v3, or Standard Library)
*   **Architecture Style**: Standard Clean Architecture (default) or **Modular Monolith (Hexagonal)** — see [Modular Monolith (Hexagonal) Architecture](#modular-monolith-hexagonal-architecture)
*   Database Scaffolding (PostgreSQL, MySQL, SQLite, or None)
*   Observability Stack (goleggo/observer integration toggle)
*   Cross-Module Communication (Hexagonal only): Direct Synchronous Calls, In-Memory Dispatcher, or Watermill (RabbitMQ/Kafka)
*   Server-Rendered UI (Standard Clean Architecture only): templ + htmx + Tailwind toggle — see [Server-Rendered UI (templ + htmx + Tailwind)](#server-rendered-ui-templ--htmx--tailwind)
*   Custom dependencies to pre-install

Upon confirmation, it creates files, initializes the Go module, runs `go get`, and cleans dependencies.

### 2. Code Generation (`gen`)

#### Generate a Full Domain Module
Generates model, repository, usecase, handler, initialization, and routing configurations, and wires them into the main routing engine:
```bash
./justgo gen <domainName>

# Example:
./justgo gen billing
```
*Note: If database scaffolding is enabled, this automatically passes the `db` pool from `main.go` through `Init(db)` to the repository constructors.*

#### Generate a Single Layer Only
Generate individual clean architecture layers on-demand without writing the full package stack:
```bash
./justgo gen <layer> <domainName>

# Example (generates only model schema file):
./justgo gen model billing
```
*Supported layers: `model`, `repository`, `usecase`, `handler`, `init`, `routes`, `view`.*

#### Append a Single Endpoint Action
Append a new endpoint method to the handler and map its route mapping inside `routes.go` automatically:
```bash
./justgo gen handler <domainName> <actionName> [options]

# Example:
./justgo gen handler billing Create --method=POST --path=/api/v1/billing/create
```
*Options:*
*   `--method`: Specifies the HTTP method (`GET`, `POST`, `PUT`, `DELETE`). *Default: GET*
*   `--path`: Custom endpoint path. *Default: /<domainName>/<actionName>*

#### Generate a Server-Rendered View (`gen view`)
Attach a server-rendered HTML view onto an already-generated domain, as a new endpoint alongside its existing JSON API (never replacing it):
```bash
./justgo gen view <domainName>

# Example:
./justgo gen view billing
```
This scaffolds `internal/<domain>/view/<domain>_view.templ`, appends a `View<Domain>` method to the existing handler and a `GET /<domain>/view` route, then runs `templ generate`. If the project doesn't have the Server-Rendered UI plumbing yet (created with the toggle off, or predating this feature), `gen view` bootstraps `internal/webassets/` and `internal/view/layout.templ` on first use and flips `UseWeb` on in `.justgo.json` — no need to re-run `justgo new`. See [Server-Rendered UI (templ + htmx + Tailwind)](#server-rendered-ui-templ--htmx--tailwind) for the full picture, including composite views spanning multiple domains.

### 3. Generate Agent/Harness Instructions (`agents`)

Generate a short instructional doc that teaches an AI coding agent how to work with this justgo-scaffolded project — which commands to run to add domains/layers/endpoints, and which generated files/markers not to hand-edit (`// [justgo:imports]`, `// [justgo:wire]`, `// [justgo:routes]`, and the `mocks/` folder).

```bash
./justgo agents
```

You'll be prompted to pick which format(s) to write, since different agents/harnesses read different files:

```
1. AGENTS.md (universal: Claude Code, Codex, Cursor, VS Code, ...)
2. Claude Code Skill (.claude/skills/justgo-workflow/SKILL.md)
3. Kiro steering (.kiro/steering/justgo-workflow.md)
4. All of the above
```

All three share the same content (tailored to the project's router/DB/observability config from `.justgo.json`) and only differ in file location and frontmatter. The command is safe to rerun any time — e.g. after enabling database scaffolding — it just overwrites the selected file(s).

### 4. Regenerate Mocks
Mocks are automatically created during module generation. If you add or modify any interface definitions in the repository or usecase layers, you can regenerate the mock files by running:
```bash
make mock
```
This runs the native Go command `go generate ./...` in the background.

---

## Modular Monolith (Hexagonal) Architecture

Projects scaffolded with `justgo new` → **Architecture Style: Modular Monolith (Hexagonal)** organize business logic into isolated bounded-context **modules** under `modules/<name>/`, each communicating through Ports & Adapters instead of directly reaching into each other's internals. This is based on the [Combining Modular Monolith and Hexagonal](https://notes.softwarearchitect.id/p/combining-modular-monolith-and-hexagonal) / [Developing Modular Monolith and Hexagonal](https://notes.softwarearchitect.id/p/developing-modular-monolith-and-hexagonal) architecture pattern.

### Module Anatomy
```text
modules/billing/
├── billing.go                      # public API: domain entity + inbound Service port (interface)
├── internal/
│   ├── ports/repository.go         # outbound port: Repository interface (private to this module)
│   ├── service/billing_service.go  # Service implementation (business logic)
│   └── adapter/
│       ├── http/billing_handler.go       # inbound adapter (HTTP controller)
│       └── repository/billing_repository.go # outbound adapter (DB access + ToDomain/FromDomain mapping)
├── factory/factory.go              # wires repository -> service -> handler (this module's only DI code)
├── module/module.go                # thin wrapper exposing New(...) + RegisterRoutes(...) for cmd/ composition
└── mocks/mock_repository.go        # mockgen output for the Repository port
```

Go's compiler enforces the boundary: only code rooted at `modules/billing/...` can import `modules/billing/internal/...`. Other modules — and `cmd/`— may only ever depend on the public API file (`billing.go`) and `module/module.go`. If one module needs to call another synchronously, define a small local interface covering just the methods you need in the calling module rather than importing the other module's public `Service` wholesale (see the comment in `factory/factory.go`) — this mirrors how services would call each other over the network if later split apart.

Each module also owns its own DB schema/queries under `db/modules/<name>/`, wired as an isolated `sql:` entry in the project's `sqlc.yaml` — no module should read or write another module's tables directly.

### Generate a Module
```bash
./justgo gen module <name>

# Example:
./justgo gen module billing
```
This scaffolds the full module tree above, wires it into `cmd/<project>/main.go` via the `// [justgo:imports]` / `// [justgo:wire]` markers (calling `<name>.New(db, msgBus).RegisterRoutes(...)`), adds its `sql:` entry to `sqlc.yaml` if database scaffolding is enabled, runs `go mod tidy`, and regenerates its repository mock. Only available in projects scaffolded with the Hexagonal architecture (`.justgo.json`'s `"architecture": "hexagonal"`).

### Cross-Module Communication
Chosen once during `justgo new` and stored in `.justgo.json`:
*   **Direct Synchronous Calls** (default): modules call each other's public `Service` interface directly, in-process.
*   **In-Memory Dispatcher**: an in-process pub/sub bus (`pkg/bus/bus.go`, Go channels) for decoupled, asynchronous module-to-module events.
*   **Watermill**: a real message broker (RabbitMQ or Kafka, `pkg/bus/`) for durable, cross-process eventing — useful if you expect to extract modules into separate services later.

Every generated module's `factory.Build(...)` and `module.New(...)` already accept the chosen bus (or `db`) as a parameter so wiring stays consistent; publishing/subscribing to actual domain events is left to you to add in the module's service layer.

### Extract a Module into a Microservice (Experimental)
```bash
./justgo extract <module> [--out=<dir>]

# Example:
./justgo extract billing --out=./billing-service
```
Copies `modules/<name>/` (plus its `pkg/database` / `pkg/bus` dependencies and `db/modules/<name>/`) into a new standalone directory, rewrites its import paths to a new Go module, bootstraps a fresh `cmd/<name>/main.go` + `.justgo.json` + `Dockerfile`/`docker-compose.yml`/`Makefile`, and runs `go mod init` / `go get` / `go mod tidy` so it builds independently. If the module still imports a sibling module (e.g. via a local cross-module interface), `extract` prints a warning listing every remaining reference for you to resolve by hand — it does not attempt to auto-resolve cross-module dependencies.

---

## Server-Rendered UI (templ + htmx + Tailwind)

An orthogonal `UseWeb` toggle, offered during `justgo new` only for **Standard Clean Architecture** projects, that scaffolds a single-binary server-rendered UI on top of whichever router you chose (Gin, Fiber v3, or Standard Library): [templ](https://templ.guide) for type-safe HTML components, vendored [htmx](https://htmx.org) for interactivity (no CDN dependency at runtime), and a standalone Tailwind CSS v4 build (no Node.js required). Views are **additive** — generated separately via `justgo gen view`, as new endpoints alongside a domain's existing JSON API, never replacing it. Reuses justgo's existing DB integration as-is; there is no separate "web" database setup.

### What Gets Scaffolded
```text
internal/
├── webassets/
│   ├── assets.go              # //go:embed static/* -> StaticFS (rooted at "static/")
│   └── static/
│       ├── css/input.css      # @import "tailwindcss"; (v4, zero-config content scanning)
│       ├── css/output.css     # placeholder until `make css` is run
│       └── js/htmx.min.js     # vendored verbatim, not fetched from a CDN
└── view/
    └── layout.templ           # shared HTML shell (Page(title string) { ... })
```
The chosen router's `main.go` mounts `/static/` from `webassets.StaticFS` (Gin: `r.StaticFS`; Fiber v3: `middleware/static`; Standard Library: `http.FileServer` + `http.StripPrefix`).

### Generate a View (`gen view`)

**Single-domain attach** — targets an already-generated domain:
```bash
./justgo gen view billing
```
Scaffolds `internal/billing/view/billing_view.templ` (reusing the domain's existing `model`/`usecase`), appends a `ViewBilling` method to the existing handler and registers `GET /billing/view` via the same `// [justgo:routes]` marker mechanism used elsewhere — the original `GET /billing` JSON route is untouched. Runs `templ generate` afterward. If the project's Server-Rendered UI plumbing doesn't exist yet, it's bootstrapped lazily on first use.

**Multi-domain composite** — combines several domains' data into one page:
```bash
./justgo gen view dashboard --from=billing,shipping
```
Creates a lightweight `internal/dashboard/` package with no model/repository/usecase of its own — just `view/dashboard_view.templ` + `handler/` + `init.go` + `routes.go`. Its `Init(...)` takes narrow local interfaces over each `--from` domain's `Usecase` (mirroring the cross-module interface convention from the Hexagonal `factory/factory.go` pattern) rather than a `db` handle directly. Every `--from` domain must already be generated (validated before touching `main.go`). Because the composite's wiring references other domains' already-constructed `Usecase` values, `gen view` also rewrites each source domain's existing throwaway inline wiring (`billing.Init(db).RegisterRoutes(r)`) in `cmd/<project>/main.go` into a two-step form (`billingDomain := billing.Init(db)` / `billingDomain.RegisterRoutes(r)`) before appending the composite's own wiring — this rewrite is idempotent and safe to run repeatedly.

### Building Styles
`justgo new` doesn't download the Tailwind binary automatically (nothing to build yet) — it prints a one-time hint instead:
```bash
make tailwindcss-install   # one-time: downloads the standalone Tailwind CLI for your OS/arch
make css                   # builds internal/webassets/static/css/output.css
```
`make run` and `make build` both gain a `templ` prerequisite so `_templ.go` files are always regenerated from `.templ` sources before compiling.

### Out of Scope (v1)
Hexagonal architecture + Web (combinatorial expansion, deferred), Tailwind CDN mode, htmx CDN mode.

---

## Template Overrides

JustGo embeds standard boilerplate layouts. You can override these with your own custom designs by placing template files inside a `templates/` folder in the directory you run the command.

The resolution order is:
1.  `templates/<router>/<name>.tmpl`
2.  `templates/<name>.tmpl`
3.  Embedded fallback configurations

### Directory Layout for Overrides:
```text
templates/
├── gin/
│   ├── main.go.tmpl
│   ├── handler.tmpl
│   ├── routes.tmpl
│   └── hex_main.go.tmpl, hex_handler.tmpl, hex_module.tmpl  # Hexagonal architecture
├── Makefile.tmpl
├── model.tmpl
├── repository.tmpl
├── usecase.tmpl
├── init.tmpl
├── env.tmpl
├── config.tmpl
├── view.tmpl                                                # Server-Rendered UI (router-independent)
├── web_assets.tmpl, web_layout.tmpl, web_tailwind_input.tmpl # Server-Rendered UI (router-independent)
├── web_htmx.min.js                                           # Server-Rendered UI (vendored, not templated)
├── composite_view.tmpl, composite_init.tmpl                  # Server-Rendered UI (router-independent)
├── gin/composite_handler.tmpl, gin/composite_routes.tmpl     # Server-Rendered UI (per-router)
└── hex_public.tmpl, hex_ports.tmpl, hex_service.tmpl,       # Hexagonal architecture
    hex_repository.tmpl, hex_factory.tmpl, hex_schema.tmpl,  # (router-independent)
    hex_query.tmpl, hex_sqlc.tmpl, bus_inmemory.tmpl,
    bus_watermill_common.tmpl, bus_watermill_rabbitmq.tmpl,
    bus_watermill_kafka.tmpl
```
You can use Go's `text/template` syntax inside these templates. The templates receive a configuration struct with the following fields (booleans unless noted):
*   `.UseDB`: True if database scaffolding is enabled.
*   `.UseObs`: True if the observability stack is enabled.
*   `.Architecture` *(string)*: `"standard"` or `"hexagonal"`.
*   `.MessageBroker` *(string, hexagonal only)*: `"direct"`, `"inmemory"`, or `"watermill"`.
*   `.BrokerBackend` *(string, hexagonal + watermill only)*: `"rabbitmq"` or `"kafka"`.
*   `.UseWeb`: True if the Server-Rendered UI toggle is enabled (Standard Clean Architecture only).

The `hex_*` templates additionally receive per-module fields when rendered via `justgo gen module`: `.ModuleName` (lowercase), `.ModuleCamel` (CamelCase), and `.ModulePath` (the project's Go module path). The `composite_*` templates instead receive `.Name`/`.NameCamel` (the composite view's own name) and `.FromDomains` (a list of `{Name, Camel, ModelPkg}` for each `--from` domain) when rendered via `justgo gen view <name> --from=...`. `web_htmx.min.js` is copied byte-for-byte, not passed through `text/template` — override it only with another verbatim htmx build, not a `.tmpl` file.

## Custom Architecture Overrides

Per-file template overrides (above) restyle individual generated files, but can't rename or reshape the *directory layout* — Standard is always `internal/<domain>/{model,repository,usecase,handler}`, Hexagonal is always `modules/<name>/{internal/{ports,service,adapter},factory,module}`. If your organization uses a structurally different convention (e.g. a domain-based Hexagonal shape with `port/{inbound,outbound}`, `domain/{entity,valueobject,dto,mapper}`, `application/usecase`, `infrastructure/{http,...}` per domain), two additional override files let you express that as an **override pack** — a `templates/` folder your organization owns and versions separately from justgo itself.

### 1. `templates/structure.txt` / `templates/structure_hexagonal.txt`

Overrides the top-level skeleton `justgo new` scaffolds (`cmd/`, `configs/`, `deployments/`, `docs/`, `internal/`-or-`modules/`, `pkg/`, `env.example`), checked in the directory you run `justgo new` from, same local-then-embedded resolution order as everything else. Use this to pre-create dirs your domain generation will populate later (e.g. `internal/shared/`, `internal/server/`, `_mock/`). Uses the same ASCII-tree format as justgo's embedded `default_structure.txt` / `default_structure_hexagonal.txt` — copy one of those as a starting point.

**This alone does not reshape what `justgo gen <domain>` generates** — that's driven by `domain_spec.json` below.

### 2. `templates/domain_spec.json`

Checked inside the generated project (same directory `justgo gen` is run from). When present, it **fully replaces** the built-in Standard layer set for `justgo gen <domain>` and `justgo gen <layer> <domain>` — regardless of the project's `architecture` setting in `.justgo.json`. Absent, both commands behave exactly as documented above.

```json
{
  "layers": [
    {"id": "entity",  "template": "entity",  "dest": "internal/{{.DomainLower}}/domain/entity/{{.DomainLower}}.go"},
    {"id": "usecase", "template": "usecase", "dest": "internal/{{.DomainLower}}/application/usecase/{{.DomainLower}}.go"},
    {"id": "http",    "template": "http_init", "dest": "internal/{{.DomainLower}}/infrastructure/http/init.go"},
    {"id": "jsonfile_repo", "template": "jsonfile_repo", "dest": "internal/{{.DomainLower}}/infrastructure/jsonfile/init.go", "requiresConfigSource": true}
  ],
  "wiring": {
    "importLine": "\t{{.DomainLower}}http \"{{.ModulePath}}/internal/{{.DomainLower}}/infrastructure/http\"",
    "wireLines": [
      "\t{{.DomainLower}}Handler := {{.DomainLower}}http.New()",
      "\t{{.RouterVar}}.HandleFunc(\"GET /{{.DomainLower}}\", {{.DomainLower}}Handler.Get)"
    ]
  }
}
```

- **`layers`**: each entry's `template` is looked up via the normal `readTemplateContent` resolution (so the layer's own content lives in an ordinary `templates/<template>.tmpl`, written by you), and `dest` is a `text/template` string executed against the same `DomainConfig` fields available to any domain template (`.ProjectName`, `.ModulePath`, `.DomainName`, `.DomainCamel`, `.DomainLower`, `.UseDB`, `.UseWeb`, `.UseConfigSource`). Set `"requiresConfigSource": true` on a layer to skip it unless the project has the Config Source toggle enabled (see below) — useful for a jsonfile-backed repository adapter that only makes sense alongside that toggle.
- **`wiring`**: `importLine`/`wireLines` are `text/template` strings (same `DomainConfig` fields, plus `.RouterVar` — the local variable your chosen router's engine/mux binds to: `r` for gin, `app` for fiber, `mux` for std) spliced into whichever file(s) in the project contain the existing `// [justgo:imports]` / `// [justgo:wire]` markers — this already works for *any* file, not just `cmd/<project>/main.go`, so point your own composition-root template (e.g. `internal/server/router.go`) at those markers and wiring lands there.
- **Granular regen**: `justgo gen <layer> <domain>` regenerates just that one layer (matched by `id`) once the domain already exists. Handler-action-append (`justgo gen handler <domain> <action>`) is **not** supported for custom specs — an override pack's HTTP layer shape is arbitrary, so there's no safe generic stub to append; wire new actions by hand or extend your own `http` template.

### 3. Config Source toggle

`justgo new` offers a "Config Source: None / Mounted JSON File" prompt (`UseConfigSource` in `.justgo.json`/`ProjectConfig`/`DomainConfig`), independent of architecture and composable with the DB toggle. When enabled, it scaffolds `pkg/configsource/config_source.go`:

```go
func Load[T any](path string) (T, error)
```

reading a path from the `CONFIG_PATH` env var (default `./configs/config.json`, wired into `internal/config/config.go` as `Config.ConfigSourcePath`) and unmarshalling its JSON into a typed struct — called once at startup (e.g. for a file mounted from a Kubernetes ConfigMap). There is no hot-reload or file-watching in v1; a changed file requires a restart to pick up.

### Out of scope

The override pack's actual templates/domain_spec.json content is yours to own and version outside this repo — justgo only provides the mechanism. Also out of scope: Kubernetes client-go ConfigMap watching, config hot-reload, and Makefile mock-target injection (add `mockgen` targets by hand, same as any other generated boilerplate you customize).
