# Web Console

Hedwig serves the administrative Web Console from the separate `src/console/` frontend at `/hedwig/console`. Set `HEDWIG_CONSOLE_DIR` when the frontend directory is not at the default development path; Docker configures this automatically. (for example `http://localhost:3060/hedwig/console`).

## Enabling login

Console authentication is disabled until **both** environment variables are configured:

| Variable | Purpose |
|---|---|
| `HEDWIG_CONSOLE_USERNAME` | Operator username |
| `HEDWIG_CONSOLE_PASSWORD` | Operator password |

Setting only one of these variables causes Hedwig to fail fast on startup. If neither is set, `POST /hedwig/console/api/login` returns `503`.

## Access tiers

- **Username & password session (Read-only)**: Grants access to **Dashboard** (`/hedwig/console/api/overview`), **WhatsApp** status, the template catalog summary (`/hedwig/console/api/templates`), dry-run YAML validation, and **Deliveries** (`/hedwig/console/api/deliveries`).
- **`HEDWIG_ADMIN_TOKEN` (Administrative access)**: Required to manage **Services**, create/edit/delete service template files (`/hedwig/console/api/templates/{service}`), view **Settings**, and read `/hedwig/metrics`. The token is kept in memory for the active browser tab only.

## Pages

- **Dashboard**: API/MongoDB health, active services count, template counts, delivery status breakdown, and recent failures/reports.
- **Services** *(requires `HEDWIG_ADMIN_TOKEN`)*: Create services (shows the `cg_live_...` key once), inspect details, rotate keys, and revoke services.
- **WhatsApp**: Provider configuration status for **Meta Cloud API** (`phone_number_id`, `waba_id`, webhook status, Graph API version, default template) and **Evolution API v2** (connection health, `evolution_max_per_minute` ceiling, risk notice), plus recent WhatsApp deliveries.
- **Templates** *(requires `HEDWIG_ADMIN_TOKEN` for editing)*: Create one YAML file per active service; add multiple message keys; configure Email (SMTP) and WhatsApp (Meta/Evolution) independently per message and locale; validate and save changes with an immediate live catalog reload. Deleting a template file does not delete its service or API key.
- **Deliveries**: Paginated delivery table with `service`, `channel`, `status`, and `delivery_id` filters, plus a sanitized detail modal.
- **Settings** *(requires `HEDWIG_ADMIN_TOKEN`)*: Non-secret installation diagnostics, resolved paths, operational limits, and what requires environment changes vs. console actions.

## Security model

- **Sessions**: 32-byte random server-side tokens (12-hour TTL) stored in an `HttpOnly`, `SameSite=Lax` cookie (`Secure` over HTTPS or `X-Forwarded-Proto: https`). `GET /hedwig/console/api/session` checks current session state and `admin_authorized` status.
- **Rate limiting**: Repeated failed logins from the same IP return `429 Too Many Requests`.
- **CSRF protection**: Cookie-authenticated `POST` and `DELETE` requests require `X-Requested-With: HedwigConsole`.
- **Secret redaction**: `HEDWIG_ADMIN_TOKEN`, `HEDWIG_CONSOLE_PASSWORD`, WhatsApp/Evolution tokens and webhook secrets, SMTP passwords, `provider_message_id`, and verification codes are never sent to the browser.
