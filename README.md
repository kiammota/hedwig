# Hedwig API

Self-hosted service for generating, storing, delivering (email & WhatsApp), and validating temporary single-use numeric codes.

![Go](https://img.shields.io/badge/Go-00ADD8?style=flat&logo=go&logoColor=white)
![MongoDB](https://img.shields.io/badge/MongoDB-47A248?style=flat&logo=mongodb&logoColor=white)
![Docker](https://img.shields.io/badge/Docker-2496ED?style=flat&logo=docker&logoColor=white)
![Nginx](https://img.shields.io/badge/Nginx-009639?style=flat&logo=nginx&logoColor=white)
![Prometheus](https://img.shields.io/badge/Prometheus-E6522C?style=flat&logo=prometheus&logoColor=white)

## Overview

Many applications need a short code to confirm an email address, a phone number, a device, or a sensitive action. Hedwig centralizes code generation, single-use validation, and channel delivery in one service.

- Multiple applications share one installation without sharing codes or credentials.
- Codes are single-use, expire automatically, and limit failed validation attempts.
- Optional **Email (SMTP)** and **WhatsApp (Meta Cloud API & Evolution API v2)** delivery endpoints generate and send codes without returning the code to the caller.
- API keys (`cg_live_...`) are stored only as SHA-256 hashes.
- MongoDB runs with authentication and mandatory TLS in the bundled stack.
- Prometheus metrics and structured JSON logs (with automatic redaction of codes, keys, and masked recipients).
- [Kickstart guide](docs/kickstart.md), [Environment variables](docs/env.md), [Web Console guide](docs/console.md), [OpenAPI specification](docs/openapi.yaml), [Bruno collection](bruno/), [Email delivery guide](docs/email-delivery.md), and [WhatsApp delivery guide](docs/whatsapp-delivery.md).

## Quick start

Requirements: Docker with Compose, `curl`, and optionally `jq`.

```bash
[ -e .env ] || cp .env.example .env
while grep -q 'replace-with-' .env; do
  sed -i "0,/replace-with-[^ ]*/s//$(openssl rand -hex 32)/" .env
done
chmod 600 .env
docker compose up -d --build
curl http://localhost:3060/hedwig
```

Load `.env` into your shell and create a service:

```bash
set -a; source .env; set +a
export SERVICE_API_KEY=$(curl -s -X POST http://localhost:3060/hedwig/admin/services \
  -H "Authorization: Bearer $HEDWIG_ADMIN_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"service":"gavion","description":"Identity API"}' | jq -r .api_key)
```

## API reference

All responses are JSON (except `GET /hedwig/webhooks/whatsapp` challenge and `GET /hedwig/metrics`). Unknown request fields are rejected. See [`docs/openapi.yaml`](docs/openapi.yaml) for full schemas.

| Method | Path | Auth | Purpose |
|---|---|---|---|
| `GET` | `/hedwig` | None | Health check |
| `POST` | `/hedwig/raw` | API key | Generate a code without storing it |
| `POST` | `/hedwig` | API key | Create or replace a stored code |
| `POST` | `/hedwig/send/email` | API key | Generate and send a code over SMTP |
| `POST` | `/hedwig/send/whatsapp` | API key | Generate and send a code over WhatsApp (`meta` or `evolution`); `{owner, to}` is enough |
| `GET` | `/hedwig/deliveries/{delivery_id}` | API key | Check delivery status |
| `POST` | `/hedwig/validate` | API key | Validate and consume a code |
| `DELETE` | `/hedwig/{owner}` | API key | Delete a code |
| `GET`, `POST` | `/hedwig/webhooks/whatsapp` | Meta HMAC | Verify webhook / receive Meta delivery events |
| `POST` | `/hedwig/webhooks/evolution` | Secret header | Receive Evolution API v2 `messages.update` and `connection.update` webhooks |
| `GET`, `POST` | `/hedwig/admin/services` | Admin | List or create services |
| `POST` | `/hedwig/admin/services/{service}/rotate-key` | Admin | Issue a new API key |
| `DELETE` | `/hedwig/admin/services/{service}` | Admin | Revoke a service |
| `GET` | `/hedwig/metrics` | Admin | Prometheus metrics |
| `GET` | `/` | None | Embedded Web Console SPA |
| `POST` | `/hedwig/console/api/login`, `/hedwig/console/api/logout` | Console | Operator session login & logout |
| `GET` | `/hedwig/console/api/session` | None / Console | Check current operator session status |
| `GET` | `/hedwig/console/api/overview`, `/hedwig/console/api/settings` | Console | Installation overview & diagnostics |
| `GET`, `POST` | `/hedwig/console/api/templates`, `/hedwig/console/api/templates/validate` | Console | Template catalog & YAML dry-run validator |
| `GET`, `PUT`, `DELETE` | `/hedwig/console/api/templates/{service}` | Admin token | Read, save, and delete one service's YAML template file |
| `GET` | `/hedwig/console/api/deliveries`, `/hedwig/console/api/deliveries/{delivery_id}` | Console | Paginated delivery inspection |

## Configuration

### Environment variables

| Variable | Required | Purpose |
|---|---|---|
| `MONGODB_URI` | Yes | Authenticated MongoDB URI. Set automatically by Docker Compose |
| `HEDWIG_MONGO_ENABLE_TLS` | No | Enable/disable MongoDB TLS in Docker Compose (`true` by default; set `false` to disable) |
| `HEDWIG_ADMIN_TOKEN` | Yes | Administrative secret, at least 32 characters |
| `HEDWIG_ADDR` | No | HTTP listen address (default `:3060`) |
| `HEDWIG_CONFIG` | No | Alternate path to `hedwig.toml` |
| `HEDWIG_TEMPLATES_DIR` | No | Directory of `<service>.yaml` template files |
| `HEDWIG_CONSOLE_USERNAME` | No | Web Console operator username (must be set with password) |
| `HEDWIG_CONSOLE_PASSWORD` | No | Web Console operator password (must be set with username) |

See [Email delivery](docs/email-delivery.md) and [WhatsApp delivery](docs/whatsapp-delivery.md) for `HEDWIG_SMTP_*` and `HEDWIG_WHATSAPP_*` variables.

### Config & template paths

Defaults follow `os.UserConfigDir()` (`~/.config` on Linux, `~/Library/Application Support` on macOS, `%AppData%` on Windows):

- Config file: `<UserConfigDir>/hedwig/hedwig.toml`.
- Templates directory: `<UserConfigDir>/hedwig/templates/` (`/etc/hedwig/templates` in Docker).

### Limits (`hedwig.toml`)

```toml
[limits]
min_digits = 6
max_digits = 128
max_owner_length = 4096
max_attempts = 5
default_expiration_seconds = 300
max_expiration_seconds = 2592000
max_body_bytes = 1048576
send_cooldown_seconds = 60
send_max_per_recipient_per_hour = 5
evolution_max_per_minute = 30
```

### Observability & Metrics

- Structured JSON logs (`slog`) to stdout.
- `GET /hedwig/metrics` exports Prometheus metrics using the `hedwig_*` prefix (`hedwig_http_requests_total`, `hedwig_http_request_duration_seconds_*`, `hedwig_deliveries_total`, `hedwig_delivery_status_total`, `hedwig_whatsapp_webhook_events_total`, `hedwig_evolution_connection_up`).

## Local development & testing

Requirements: the Go version declared in [`src/go.mod`](src/go.mod) and a reachable MongoDB instance for integration tests.

```bash
cd src
go build -o hedwig .
./hedwig check
go test -race ./...
```

On Windows without CGO/`gcc`, run `go test -count=1 ./...` (`-race` requires `CGO_ENABLED=1`).

Integration tests run against MongoDB when `HEDWIG_TEST_MONGODB_URI` is set. Live Meta Graph API tests run only with `-tags=live` and `HEDWIG_TEST_WHATSAPP_LIVE=1`.

For local end-to-end WhatsApp testing without Meta or Evolution credentials, use the `fakegraph` + `fakeevolution` overlay:

```bash
docker compose -f docker-compose.yml -f docker-compose.dev.yml up -d --build
```

## WhatsApp Providers (Meta & Evolution API v2)

Hedwig supports two WhatsApp providers behind the single `whatsapp` channel:

| Provider | What it is | Setup | Message text | Status | Best for |
|---|---|---|---|---|---|
| `meta` | WhatsApp Business Platform Cloud API | Business account, approved template, token | Fixed by approved template | Official, supported by Meta | Production |
| `evolution` | Self-hosted Evolution API v2 server | Running Evolution API v2, instance, **instance API key** | Plain text composed by Hedwig | **Unofficial** (WhatsApp Web protocol) | Development, internal tools, low volume |

> **Honest risk notice:** Evolution API instances connected via QR code use the unofficial WhatsApp Web protocol, which violates Meta's Terms of Service and can lead to number restriction or bans. Keep `evolution_max_per_minute` conservative (default `30`), use a dedicated number for testing, and switch to `meta` for production.

### One-request sending & installation defaults

With `HEDWIG_WHATSAPP_ALLOW_DEFAULTS=true` (default), a service file is optional and a minimal request works out of the box:

```bash
curl -X POST http://localhost:3060/hedwig/send/whatsapp \
  -H "Authorization: Bearer $SERVICE_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"owner":"user-123","to":"+5511999990001"}'
```

- **Evolution**: uses Hedwig's built-in verification message (`en` / `pt-BR`) and `HEDWIG_DEFAULT_LOCALE` (default `en`).
- **Meta**: set `HEDWIG_WHATSAPP_META_DEFAULT_TEMPLATE` and `HEDWIG_WHATSAPP_META_DEFAULT_LANGUAGE` (default `en_US`) to allow minimal requests without per-service YAML files.
- **Upgrade / strict mode**: set `HEDWIG_WHATSAPP_PROVIDER=meta` and `HEDWIG_WHATSAPP_ALLOW_DEFAULTS=false` to require explicit per-service templates.

### Evolution API v2 quickstart

Hedwig connects to an existing Evolution API v2 server (`POST /message/sendText/{instance}`) using the **per-instance API key** (`apikey` header) — never the global admin key:

```bash
export HEDWIG_EVOLUTION_URL=http://localhost:8080
export HEDWIG_EVOLUTION_API_KEY=your-instance-api-key
export HEDWIG_EVOLUTION_INSTANCE=my-instance
export HEDWIG_EVOLUTION_WEBHOOK_SECRET=your-webhook-secret   # optional, enables POST /hedwig/webhooks/evolution
```

Verify connectivity and send a test code (`000000`) without needing MongoDB:

```bash
./hedwig check --online
./hedwig test-send --to +5511999990001
```

*Note on Evolution webhooks:* Different Evolution API v2.x releases accept either a flat `{enabled, url, events, headers}` or wrapped `{webhook: {enabled, url, events, headers}}` payload on `POST /webhook/set/{instance}`; include `X-Hedwig-Webhook-Secret: $HEDWIG_EVOLUTION_WEBHOOK_SECRET` in `headers` and subscribe to `MESSAGES_UPDATE` and `CONNECTION_UPDATE`.

## Web Console

Hedwig includes an embedded administrative Web Console served directly from the `hedwig-api` binary at `/hedwig/console` (for example `http://127.0.0.1:3060/hedwig/console`).

### Configuration

Console authentication is **disabled by default** until both environment variables are set:

- `HEDWIG_CONSOLE_USERNAME`: Operator username
- `HEDWIG_CONSOLE_PASSWORD`: Operator password (must be non-empty; setting only one of the two variables causes startup to fail fast)

### Features

- **Dashboard**: API/MongoDB health, active services, template counts, delivery status breakdown, and recent failures/reports.
- **Services**: List registered services, create new services (one-time `cg_live_...` key reveal), rotate keys, revoke services, and inspect configured channels.
- **WhatsApp**: Provider configuration status (Meta Cloud API `phone_number_id`, `waba_id`, Graph API version, webhook status; Evolution API v2 connection health, rate ceiling, and risk notice) and recent WhatsApp deliveries.
- **Templates**: Admin-managed service template workspace. Create multiple message keys per service and configure Email (SMTP) and WhatsApp (Meta/Evolution) content independently per locale. Saving validates the YAML and hot-reloads the active catalog.
- **Deliveries**: Paginated, filterable delivery history (`service`, `channel`, `status`, `delivery_id`) with sanitized detail inspection.
- **Settings**: Non-secret installation diagnostics, resolved paths, operational limits, and console-mutable vs. environment-managed configuration scope.

### Security Notes

- Operator sessions use server-side random tokens stored in an `HttpOnly`, `SameSite=Lax` cookie (`Secure` when served over HTTPS or `X-Forwarded-Proto: https`).
- Login attempts are rate-limited per client IP (`429 Too Many Requests` after repeated failures).
- Cookie-authenticated mutations require `X-Requested-With: HedwigConsole` to protect against CSRF.
- Secrets (`HEDWIG_ADMIN_TOKEN`, `HEDWIG_CONSOLE_PASSWORD`, WhatsApp tokens/secrets, SMTP passwords, provider message IDs, and verification codes) are never exposed to the browser.

## Project layout

```text
.
├── src/
│   ├── main.go                          Wiring and subcommand dispatch (serve | check | test-send)
│   ├── check.go                         Configuration, template, and online provider validator
│   ├── test_send.go                     Terminal test-send command (no MongoDB required)
│   ├── internal/
│   │   ├── core/                        Domain rules, ports, and use cases (stdlib only)
│   │   ├── store/
│   │   │   ├── mongo/                   MongoDB repository implementation
│   │   │   └── memory/                  In-memory store for tests
│   │   ├── delivery/
│   │   │   ├── catalog/                 YAML template loader & validator + built-in defaults
│   │   │   ├── email/                   SMTP sender
│   │   │   └── whatsapp/
│   │   │       ├── meta/                Meta Graph API client, error classifier, webhooks
│   │   │       └── evolution/           Evolution API v2 client, health poller, webhooks
│   │   ├── gateway/                     HTTP router, auth, handlers, console API & embedded SPA
│   │   ├── config/                      TOML limits, env aliases, OS config paths
│   │   └── architecture_test.go         Import-layering enforcement test
│   └── tools/
│       ├── fakegraph/                   Stdlib-only local Meta Graph API simulator
│       └── fakeevolution/               Stdlib-only local Evolution API v2 simulator
├── docs/
│   ├── kickstart.md                     Step-by-step local quickstart
│   ├── console.md                       Web Console guide & security model
│   ├── openapi.yaml                     OpenAPI 3.1 specification
│   ├── email-delivery.md                SMTP & template guide
│   └── whatsapp-delivery.md             WhatsApp Cloud API & webhook guide
├── templates/                           Service YAML templates (example.yaml.dist)
├── bruno/                               Bruno request collection
├── deploy/nginx/                        Optional TLS and rate-limiting proxy
├── .github/workflows/                   CI pipeline
├── docker-compose.yml                   MongoDB, hedwig-api, and optional edge proxy
├── docker-compose.dev.yml               Local fakegraph + fakeevolution overlay
├── Dockerfile
└── .env.example
```

## License

Released under the [GPL-2.0 License](LICENSE).
