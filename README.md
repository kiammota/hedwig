# Hedwig

<div align="center">

<img width="2560" height="800" alt="hedwig-banner" src="https://github.com/user-attachments/assets/a062fdeb-8157-46bd-b6dc-f94fdb3eb99e" />

![Go](https://img.shields.io/badge/Go-00ADD8?style=flat&logo=go&logoColor=white)
![MongoDB](https://img.shields.io/badge/MongoDB-47A248?style=flat&logo=mongodb&logoColor=white)
![Docker](https://img.shields.io/badge/Docker-2496ED?style=flat&logo=docker&logoColor=white)
![Nginx](https://img.shields.io/badge/Nginx-009639?style=flat&logo=nginx&logoColor=white)
![Prometheus](https://img.shields.io/badge/Prometheus-E6522C?style=flat&logo=prometheus&logoColor=white)

**Self-hosted service for generating, storing, delivering (email & WhatsApp), and validating temporary single-use verification codes.**

</div>


## Overview

Many applications need a short code to confirm an email address, a phone number, a device, or a sensitive action. Hedwig centralizes code generation, single-use validation, and channel delivery in one service.

- Multiple applications share one installation without sharing codes or credentials.
- Codes are single-use, expire automatically, and limit failed validation attempts.
- Optional **Email (SMTP)** and **WhatsApp (Meta Cloud API & Evolution API v2)** delivery endpoints generate and send codes without returning the code to the caller.
- API keys (`hw_live_...`) are stored only as SHA-256 hashes.
- The bundled Docker Compose stack uses MongoDB authentication and TLS, with a separate least-privilege application account.
- Prometheus metrics and structured JSON logs (with automatic redaction of codes, keys, and masked recipients).
- [Kickstart guide](docs/kickstart.md), [Environment variables](docs/env.md), [Web Console guide](docs/console.md), [OpenAPI specification](docs/openapi.yaml), [Bruno collection](bruno/), [Email delivery guide](docs/email-delivery.md), [WhatsApp delivery guide](docs/whatsapp-delivery.md), and [Code generation guide](docs/code-generation.md).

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

API endpoints return JSON unless noted otherwise. The Console serves HTML, CSS, and JavaScript. In `dev` builds, the Swagger UI serves HTML and its OpenAPI route serves YAML. The Meta webhook challenge returns plain text, and Prometheus metrics use the text exposition format. Unknown JSON request fields are rejected. See [`docs/openapi.yaml`](docs/openapi.yaml) for request and response schemas.

| Method | Path | Auth | Purpose |
|---|---|---|---|
| `GET` | `/hedwig` | None | Health check |
| `POST` | `/hedwig/raw` | API key | Generate a complete code from the required `regex` expression without storing it |
| `POST` | `/hedwig` | API key | Create or replace a stored code using the required `regex` expression |
| `POST` | `/hedwig/send/email` | API key | Generate and send a code over SMTP using the required `regex` expression |
| `POST` | `/hedwig/send/whatsapp` | API key | Generate and send a code over WhatsApp (`meta` or `evolution`); `regex` is required |
| `GET` | `/hedwig/deliveries/{delivery_id}` | API key | Check delivery status |
| `POST` | `/hedwig/validate` | API key | Validate and consume a code |
| `DELETE` | `/hedwig/{owner}` | API key | Delete a code |
| `GET`, `POST` | `/hedwig/webhooks/whatsapp` | Verify token (GET), HMAC signature (POST) | Verify the Meta webhook / receive delivery events |
| `POST` | `/hedwig/webhooks/evolution` | Secret header | Receive Evolution API v2 `messages.update` and `connection.update` webhooks |
| `GET`, `POST` | `/hedwig/admin/services` | Admin | List or create services |
| `POST` | `/hedwig/admin/services/{service}/rotate-key` | Admin | Issue a new API key |
| `DELETE` | `/hedwig/admin/services/{service}` | Admin | Revoke a service |
| `GET` | `/hedwig/metrics` | Admin | Prometheus metrics |
| `GET` | `/hedwig/console` | None | Web Console frontend |
| `POST` | `/hedwig/console/api/login` | None | Create an operator session |
| `POST` | `/hedwig/console/api/logout` | `X-Requested-With: HedwigConsole` | End the current session and clear its cookie |
| `GET` | `/hedwig/console/api/session` | Console session or admin token | Check the current operator session |
| `GET` | `/hedwig/console/api/overview` | Console session or admin token | Installation overview |
| `GET` | `/hedwig/console/api/settings` | Admin token | Non-secret installation diagnostics |
| `GET` | `/hedwig/console/api/logs` | Console session or admin token | Recent sanitized application logs |
| `GET` | `/hedwig/console/api/templates` | Console session or admin token | Read the loaded template catalog |
| `POST` | `/hedwig/console/api/templates/validate` | Console session or admin token | Validate template YAML without saving it |
| `GET`, `PUT`, `DELETE` | `/hedwig/console/api/templates/{service}` | Admin token | Read, save, and delete one service's YAML template file |
| `GET` | `/hedwig/console/api/deliveries`, `/hedwig/console/api/deliveries/{delivery_id}` | Console session or admin token | Paginated delivery inspection |

## Configuration

### Environment variables

| Variable | Required | Purpose |
|---|---|---|
| `MONGODB_URI` | Outside Compose | Authenticated MongoDB URI. The Compose entrypoint builds it automatically from the application credentials |
| `MONGO_ROOT_USERNAME`, `MONGO_ROOT_PASSWORD` | No | MongoDB administrator credentials used only for initialization and bootstrap |
| `HEDWIG_MONGO_USER`, `HEDWIG_MONGO_PASSWORD` | No | Application credentials with `readWrite` access to the `hedwig` database |
| `HEDWIG_MONGO_ENABLE_TLS` | No | Enable/disable MongoDB TLS in Docker Compose (`true` by default; set `false` for local development) |
| `HEDWIG_ADMIN_TOKEN` | Yes | Administrative secret, at least 32 characters |
| `HEDWIG_ADDR` | No | HTTP listen address (default `:3060`) |
| `HEDWIG_CONFIG` | No | Alternate path to `hedwig.toml` |
| `HEDWIG_TEMPLATES_DIR` | No | Directory of `<service>.yaml` template files |
| `HEDWIG_CONSOLE_USERNAME` | No | Web Console operator username (must be set with password) |
| `HEDWIG_CONSOLE_PASSWORD` | No | Web Console operator password (must be set with username) |

See [Environment variables](docs/env.md) for the full list, including SMTP, Meta, and Evolution settings.

### Config & template paths

Defaults follow `os.UserConfigDir()` (`~/.config` on Linux, `~/Library/Application Support` on macOS, `%AppData%` on Windows):

- Config file: `<UserConfigDir>/hedwig/hedwig.toml`.
- Templates directory: `<UserConfigDir>/hedwig/templates/` (`/etc/hedwig/templates` in Docker).

### Limits (`hedwig.toml`)

Code format and length are supplied per request with the required `regex` field. The expression uses RFC 9485 I-Regexp syntax; Hedwig generates only complete matches of 1–256 characters from a safe printable-ASCII subset. Spaces, non-ASCII characters, and characters that can trigger HTML or WhatsApp message formatting are excluded. Patterns are limited to 1,024 UTF-8 bytes. WhatsApp delivery keeps its provider-compatible 15-character ceiling. See the [Code generation guide](docs/code-generation.md) for syntax, examples, and processing limits.

```toml
[limits]
max_owner_length = 4096
max_attempts = 5
default_expiration_seconds = 300
max_expiration_seconds = 2592000
max_body_bytes = 1048576
send_cooldown_seconds = 60
send_max_per_recipient_per_hour = 5
evolution_max_per_minute = 30
```

Older `min_digits` and `max_digits` entries are ignored when an existing `hedwig.toml` is loaded. Remove them when convenient; they no longer control code generation.

### Observability & Metrics

- Structured JSON logs (`slog`) to stdout.
- `GET /hedwig/metrics` exports Prometheus metrics using the `hedwig_*` prefix (`hedwig_http_requests_total`, `hedwig_http_request_duration_seconds_*`, `hedwig_deliveries_total`, `hedwig_delivery_status_total`, `hedwig_whatsapp_webhook_events_total`, `hedwig_evolution_connection_up`).

## Local development & testing

Requirements: the Go version declared in [`src/api/go.mod`](src/api/go.mod) and a reachable MongoDB instance for integration tests.

```bash
cd src/api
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
  -d '{"owner":"user-123","to":"+5511999990001","regex":"[0-9]{6}"}'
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

Hedwig includes an administrative Web Console served by the API from the separate `src/console/` static frontend at `/hedwig/console` (for example `http://127.0.0.1:3060/hedwig/console`).

### Configuration

Console authentication is **disabled by default** until both environment variables are set:

- `HEDWIG_CONSOLE_USERNAME`: Operator username
- `HEDWIG_CONSOLE_PASSWORD`: Operator password (must be non-empty; setting only one of the two variables causes startup to fail fast)

### Features

- **Dashboard**: API/MongoDB health, active services, template counts, delivery status breakdown, and recent failures/reports.
- **Services**: List registered services, create new services (one-time `hw_live_...` key reveal), rotate keys, revoke services, and inspect configured channels.
- **WhatsApp**: Provider configuration status (Meta Cloud API `phone_number_id`, `waba_id`, Graph API version, webhook status; Evolution API v2 connection health, rate ceiling, and risk notice) and recent WhatsApp deliveries.
- **Templates**: Admin-managed service template workspace. Create multiple message keys per service and configure Email (SMTP) and WhatsApp (Meta/Evolution) content independently per locale. Saving validates the YAML and hot-reloads the active catalog.
- **Deliveries**: Paginated, filterable delivery history (`service`, `channel`, `status`, and free-text `q`) with sanitized detail inspection.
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
│   ├── api/                             Go API module and runtime
│   │   ├── main.go                      Wiring and subcommand dispatch
│   │   ├── internal/                    Domain, storage, delivery, gateway, config
│   │   └── tools/                       Local provider simulators
│   └── console/                         Standalone ES2022 frontend (HTML, CSS, JS)
├── docs/
├── templates/
├── bruno/
├── deploy/nginx/
├── .github/workflows/
├── docker-compose.yml
├── docker-compose.dev.yml
├── Dockerfile
└── .env.example
```

## License

Released under the [GPL-2.0 License](LICENSE).
