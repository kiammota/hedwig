# Web Console

Hedwig serves an embedded administrative Web Console at `/` (for example `http://localhost:3060/`).

## Enabling login

Console authentication is disabled until **both** environment variables are configured:

| Variable | Purpose |
|---|---|
| `HEDWIG_CONSOLE_USERNAME` | Operator username |
| `HEDWIG_CONSOLE_PASSWORD` | Operator password |

Setting only one of these variables causes Hedwig to fail fast on startup. If neither is set, `POST /console/api/login` returns `503`.

## Pages

- **Dashboard**: API/MongoDB health, active services, template counts, delivery status breakdown, and recent failures/reports.
- **Services**: Create services (shows the `cg_live_...` key once), inspect details, rotate keys, and revoke services.
- **WhatsApp**: Provider configuration status for **Meta Cloud API** (`phone_number_id`, `waba_id`, webhook status, Graph API version, default template) and **Evolution API v2** (connection health, `evolution_max_per_minute` ceiling, risk notice), plus recent WhatsApp deliveries.
- **Templates**: Read-only catalog view across services/locales and a dry-run YAML validator (`POST /console/api/templates/validate`).
- **Deliveries**: Paginated delivery table with `service`, `channel`, `status`, and `delivery_id` filters, plus a sanitized detail modal.
- **Settings**: Non-secret installation diagnostics, resolved paths, operational limits, and what requires environment changes vs. console actions.

## Security model

- **Sessions**: 32-byte random server-side tokens (12-hour TTL) stored in an `HttpOnly`, `SameSite=Lax` cookie (`Secure` over HTTPS or `X-Forwarded-Proto: https`). `GET /console/api/session` checks current session state.
- **Rate limiting**: Repeated failed logins from the same IP return `429 Too Many Requests`.
- **CSRF protection**: Cookie-authenticated `POST` and `DELETE` requests require `X-Requested-With: HedwigConsole`.
- **Secret redaction**: `HEDWIG_ADMIN_TOKEN`, `HEDWIG_CONSOLE_PASSWORD`, WhatsApp/Evolution tokens and webhook secrets, SMTP passwords, `provider_message_id`, and verification codes are never sent to the browser.
