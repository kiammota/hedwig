# Environment Variables (`.env`)

Complete reference for all environment variables supported by Hedwig and `docker-compose.yml`.

## Server & Authentication

| Variable | Required | Default | Description |
| --- | --- | --- | --- |
| `HEDWIG_ADMIN_TOKEN` | Yes | — | Administrative Bearer token (minimum 32 characters) used for `/hedwig/admin/*`, `/hedwig/metrics`, and direct Console API access. |
| `HEDWIG_ADDR` | No | `:3060` | Listen address and port for the HTTP server. |
| `HEDWIG_BUILD_TYPE` | No | `release` | Build/runtime mode: `dev` exposes unauthenticated `GET /hedwig/swagger` (Swagger UI) and `GET /hedwig/swagger/openapi.yaml`; `release` disables those routes. |
| `MONGODB_URI` | Yes (outside Compose) | Built by Compose | MongoDB connection string. In `docker-compose.yml`, it is automatically constructed from `HEDWIG_MONGO_USER`, `HEDWIG_MONGO_PASSWORD`, and `HEDWIG_MONGO_ENABLE_TLS` when unset. |
| `HEDWIG_CONFIG` | No | `$XDG_CONFIG_HOME/hedwig/hedwig.toml` | Explicit path to the `hedwig.toml` configuration file. |
| `HEDWIG_TEMPLATES_DIR` | No | `/etc/hedwig/templates` (Docker) | Directory containing per-service YAML message templates. |
| `HEDWIG_DEFAULT_LOCALE` | No | `en` | Default locale used for template selection when the caller does not specify `locale` (e.g., `pt-BR`, `en`). |

## MongoDB (Docker Compose)

| Variable | Required | Default | Description |
| --- | --- | --- | --- |
| `HEDWIG_MONGO_USER` | No | `hedwig` | Admin username created in the dedicated Compose MongoDB instance and used by `hedwig-api`. |
| `HEDWIG_MONGO_PASSWORD` | No | Same as `HEDWIG_MONGO_USER` | Password for the Compose MongoDB user. |
| `HEDWIG_MONGO_ENABLE_TLS` | No | `true` | Controls whether Compose MongoDB requires TLS (`true` auto-generates dev certificates; `false` disables TLS). |

## Web Console (`/`)

| Variable | Required | Default | Description |
| --- | --- | --- | --- |
| `HEDWIG_CONSOLE_USERNAME` | No | — | Web Console operator username. Must be set together with `HEDWIG_CONSOLE_PASSWORD` to enable Web Console login. |
| `HEDWIG_CONSOLE_PASSWORD` | No | — | Web Console operator password (required when `HEDWIG_CONSOLE_USERNAME` is set). |

## Email Delivery (SMTP)

| Variable | Required | Default | Description |
| --- | --- | --- | --- |
| `HEDWIG_SMTP_HOST` | No | — | SMTP server hostname. Setting this enables outbound email delivery. |
| `HEDWIG_SMTP_FROM_ADDRESS` | Yes (when `HEDWIG_SMTP_HOST` is set) | — | Sender email address (`From`). |
| `HEDWIG_SMTP_PORT` | No | `587` | SMTP server port (`1` to `65535`). |
| `HEDWIG_SMTP_SECURITY` | No | `starttls` | SMTP transport security mode: `starttls`, `tls`, or `none`. |
| `HEDWIG_SMTP_USERNAME` | No | — | SMTP authentication username (must be set together with `HEDWIG_SMTP_PASSWORD` and cannot be used with `HEDWIG_SMTP_SECURITY=none`). |
| `HEDWIG_SMTP_PASSWORD` | No | — | SMTP authentication password. |
| `HEDWIG_SMTP_TIMEOUT_SECONDS` | No | `5` | SMTP operation timeout in seconds (`1` to `8`). |

## WhatsApp — Provider Selection

| Variable | Required | Default | Description |
| --- | --- | --- | --- |
| `HEDWIG_WHATSAPP_PROVIDER` | No | Auto | Default WhatsApp provider when installation-level routing is used: `meta` or `evolution`. Required if both providers are configured simultaneously. |
| `HEDWIG_WHATSAPP_ALLOW_DEFAULTS` | No | `true` | When `true`, allows falling back to installation-level WhatsApp defaults when a service has no specific WhatsApp template. |

## WhatsApp — Meta Cloud API

| Variable | Required | Default | Description |
| --- | --- | --- | --- |
| `HEDWIG_WHATSAPP_ACCESS_TOKEN` | No | — | Meta Graph API access token (must be set together with `HEDWIG_WHATSAPP_PHONE_NUMBER_ID`). |
| `HEDWIG_WHATSAPP_PHONE_NUMBER_ID` | No | — | Meta Cloud API sender phone number ID. |
| `HEDWIG_WHATSAPP_WABA_ID` | No | — | WhatsApp Business Account (WABA) ID, used for Console diagnostics. |
| `HEDWIG_WHATSAPP_APP_SECRET` | No | — | Meta App Secret used to verify webhook HMAC signatures (must be set together with `HEDWIG_WHATSAPP_VERIFY_TOKEN`). |
| `HEDWIG_WHATSAPP_VERIFY_TOKEN` | No | — | Verification token for Meta `GET /hedwig/webhooks/whatsapp` challenge requests. |
| `HEDWIG_WHATSAPP_API_VERSION` | No | `v27.0` | Meta Graph API version. |
| `HEDWIG_WHATSAPP_API_BASE_URL` | No | `https://graph.facebook.com` | Base URL for Meta Graph API requests (must use `https` unless loopback for testing). |
| `HEDWIG_WHATSAPP_TIMEOUT_SECONDS` | No | `5` | Meta Graph API request timeout in seconds (`1` to `8`). |
| `HEDWIG_WHATSAPP_META_DEFAULT_TEMPLATE` | No | — | Default Meta authentication template name used when `HEDWIG_WHATSAPP_ALLOW_DEFAULTS=true`. |
| `HEDWIG_WHATSAPP_META_DEFAULT_LANGUAGE` | No | `en_US` | Default language code for the Meta authentication template (e.g., `pt_BR`, `en_US`). |
| `HEDWIG_WHATSAPP_META_DEFAULT_CODE_EXPIRATION_MINUTES` | No | — | Expiration time in minutes displayed in the default Meta authentication template (positive integer). |

## WhatsApp — Evolution API v2

| Variable | Required | Default | Description |
| --- | --- | --- | --- |
| `HEDWIG_EVOLUTION_URL` | No | — | Base URL of the Evolution API instance (`https`, or `http` only for loopback, private IP, or single-label hostnames). Must be set together with `HEDWIG_EVOLUTION_API_KEY` and `HEDWIG_EVOLUTION_INSTANCE`. |
| `HEDWIG_EVOLUTION_API_KEY` | No | — | Evolution API key (`apikey`). |
| `HEDWIG_EVOLUTION_INSTANCE` | No | — | Evolution API instance name (`^[A-Za-z0-9_.-]{1,100}$`). |
| `HEDWIG_EVOLUTION_WEBHOOK_SECRET` | No | — | Shared secret expected on incoming `POST /hedwig/webhooks/evolution` requests. |
| `HEDWIG_EVOLUTION_TIMEOUT_SECONDS` | No | `5` | Evolution API request timeout in seconds (`1` to `8`). |
| `HEDWIG_EVOLUTION_DELAY_MS` | No | `0` | Optional delay in milliseconds sent to Evolution API before message dispatch (`>= 0`). |
