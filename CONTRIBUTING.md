# Contributing to Hedwig

Thank you for contributing to **Hedwig**! This guide explains the project's architecture, local setup, testing workflow, security invariants, and pull request conventions so your changes integrate cleanly.

## License

Hedwig is released under the [GNU General Public License v2.0](LICENSE). All contributions are submitted under the same license.

---

## 1. Architecture & Layering Rules

Hedwig uses a strict layered architecture inside `src/api/internal/`, enforced automatically by `src/api/internal/architecture_test.go` (`TestLayeredArchitectureImports`). Builds and tests will fail if a package imports a forbidden layer.

| Package | Allowed Imports | Responsibility |
|---|---|---|
| `internal/core` | Go standard library only | Domain types, validation rules, ports (interfaces), and use cases |
| `internal/config` | Stdlib, `internal/core` | TOML config loading, OS config paths, and environment variable parsing |
| `internal/store/memory` | Stdlib, `internal/core` | In-memory `Store` implementation for fast unit tests |
| `internal/store/mongo` | Stdlib, `internal/core`, `go.mongodb.org/mongo-driver/v2/*` | MongoDB `Store` implementation and indexes |
| `internal/delivery/catalog` | Stdlib, `internal/core`, `go.yaml.in/yaml/v3` | YAML template loading, locale fallback, and validation |
| `internal/delivery/email` | Stdlib, `internal/core`, `github.com/wneessen/go-mail` | SMTP sender |
| `internal/delivery/whatsapp` | Stdlib, `internal/core` | Meta Cloud API client, error classifier, and webhook signature verification |
| `internal/gateway` | Stdlib, `internal/core`, `internal/delivery/whatsapp` | HTTP router, auth middleware, handlers, metrics, and Web Console API |
| `src/api/main.go` | All internal packages | Dependency wiring and `serve` / `check` subcommand dispatch |
| `src/api/tools/fakegraph` | Go standard library only | Local Meta Graph API simulator for development and testing |

**Key rule:** Never import `store/*` or `delivery/email` or `delivery/catalog` into `gateway`. Define interfaces (ports) in `internal/core` and inject implementations from `src/api/main.go`.

---

## 2. Local Development Setup

### Prerequisites
- **Go**: version declared in `src/api/go.mod`
- **Docker & Docker Compose**: for running MongoDB (and optional `fakegraph` / Nginx edge)
- **Node.js 18+** *(optional, for Web Console frontend checks)*: zero external `npm` dependencies are used

### Running locally with Docker Compose

1. Prepare `.env`:
   ```bash
   cp .env.example .env
   while grep -q 'replace-with-' .env; do
     sed -i "0,/replace-with-[^ ]*/s//$(openssl rand -hex 32)/" .env
   done
   chmod 600 .env
   ```
2. Choose a Compose mode:
   - **Standard (MongoDB with TLS):**
     ```bash
     docker compose up -d --build
     ```
   - **Local without MongoDB TLS:**
     ```bash
     docker compose -f docker-compose.yml -f docker-compose.notls.yml up -d --build
     ```
   - **Local with `fakegraph` (WhatsApp simulator):**
     ```bash
     docker compose -f docker-compose.yml -f docker-compose.notls.yml -f docker-compose.dev.yml up -d --build
     ```

### Running the Go binary directly

```bash
cd src/api
go build -o hedwig .
./hedwig check    # validates config and template YAML files without starting HTTP
./hedwig serve    # starts the API and Web Console
```

---

## 3. Running Tests & Checks

Before opening a pull request, run the API checks from `src/api/`:

```bash
cd src/api
gofmt -w .
go vet ./...
go test -race -count=1 ./...
```

### MongoDB Integration Tests

`internal/store/mongo` integration tests run when `HEDWIG_TEST_MONGODB_URI` is set:

```bash
HEDWIG_TEST_MONGODB_URI="mongodb://localhost:27017/?directConnection=true" \
  go test -race -count=1 ./internal/store/mongo/...
```

### Web Console Frontend Checks

Run these commands from the repository root (after the Go checks):

```bash
cd ../..
```

The Web Console (`src/console/`) uses zero-dependency ES2022 modules and is served as static files by the API. Verify syntax and unit tests with Node.js:

```bash
for f in src/console/*.js src/console/pages/*.js; do
  node --check "$f"
done
node --test src/console/console_test.mjs src/console/template_api_test.mjs
```

### Shell Script Checks

If you modify scripts under `scripts/`, validate syntax and TLS helper tests:

```bash
sh -n scripts/generate-dev-mongo-tls.sh scripts/test-dev-mongo-tls.sh scripts/bootstrap-mongo.sh
sh scripts/test-dev-mongo-tls.sh
```

---

## 4. Security & Privacy Invariants

Hedwig handles authentication codes, API keys, and messaging credentials. Every change must preserve these rules:

- **No secret leakage:** Never log, return in API responses, or expose to browser JS any plain-text verification codes, `cg_live_...` keys (except the one-time create/rotate response), `HEDWIG_ADMIN_TOKEN`, `HEDWIG_CONSOLE_PASSWORD`, session tokens, SMTP passwords, WhatsApp access tokens/app secrets, `provider_message_id`, or raw webhook payloads.
- **No default credentials:** Never hardcode fallback passwords, admin tokens, or API keys. Fail fast on partial configuration (e.g., setting `HEDWIG_CONSOLE_USERNAME` without `HEDWIG_CONSOLE_PASSWORD`).
- **Constant-time secret comparison:** Always use `crypto/subtle.ConstantTimeCompare` (or the existing `secureEqual` helper) for tokens, passwords, and webhook signatures.
- **Web Console session & CSRF rules:**
  - Sessions must stay in `HttpOnly`, `SameSite=Lax` cookies (`Secure` when HTTPS or `X-Forwarded-Proto: https`).
  - Never store credentials or session tokens in `localStorage` or `sessionStorage`.
  - All cookie-authenticated mutations (`POST`, `PUT`, `PATCH`, `DELETE`) must require `X-Requested-With: HedwigConsole`.
  - Always escape dynamic strings rendered into HTML with `escapeHTML()` in `console/components.js`.
- **Strict request parsing:** HTTP JSON handlers must reject unknown fields (`DisallowUnknownFields`).

---

## 5. Feature Checklists

### Adding or changing an HTTP endpoint
1. Implement domain logic in `internal/core` first, keeping `gateway` thin.
2. If storage changes are needed, implement them in **both** `internal/store/memory` and `internal/store/mongo`.
3. Register the route and low-cardinality `RouteLabel` in `internal/gateway/server.go` and `internal/gateway/observability.go`.
4. Add unit tests in `internal/gateway/*_test.go`.
5. Update `docs/openapi.yaml`, `bruno/`, and `README.md`.

### Adding or changing Web Console views
1. Keep the frontend dependency-free (plain ES2022 modules + CSS in `src/console/`).
2. Route all HTTP calls through `api.js` so `credentials: "same-origin"`, `X-Requested-With`, and `401` handling stay consistent.
3. Add or update unit tests in `src/console/console_test.mjs` and backend API tests in `src/api/internal/gateway/console_test.go`.

### Adding or changing documentation / Bruno requests
1. Keep Markdown guides concise, accurate, and aligned with actual environment variable names (`HEDWIG_*`).
2. Test Bruno requests against a running local stack using the `local` environment (`bruno/environments/local.bru`).

---

## 6. Commit & Pull Request Guidelines

- Keep pull requests focused on a single concern (feature, bugfix, refactor, or docs).
- Use short, descriptive commit prefixes matching the repository history:
  - `add:` for new features or files
  - `fix:` for bug fixes
  - `refactor:` for structural improvements without behavior changes
  - `docs:` for documentation and Bruno collection updates
- Ensure CI passes (`go test -race -count=1 ./...` including `architecture_test.go` and MongoDB integration tests).
