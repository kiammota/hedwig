# Web Console

Hedwig serves the Web Console from the separate `src/console/` frontend at `http://localhost:3060/hedwig/console`. The API serves the HTML, CSS, and JavaScript files; the Console uses the API for data and actions. The Docker image sets `HEDWIG_CONSOLE_DIR=/app/console` automatically.

## Enable sign-in

Set both environment variables to enable operator sign-in:

| Variable | Purpose |
| --- | --- |
| `HEDWIG_CONSOLE_USERNAME` | Operator username |
| `HEDWIG_CONSOLE_PASSWORD` | Operator password |

Set both values or leave both empty. Setting only one makes the API fail during startup. If both are empty, the sign-in endpoint returns `503`. The static frontend remains public, but its data endpoints still require authentication.

## Access levels

The Console has two access levels:

- **Operator session**: Sign in with the Console username and password. This allows read-only access to the Dashboard, WhatsApp status, template catalog, delivery history, and application logs. It can also run the template YAML validator without saving a file.
- **Admin token**: Use `HEDWIG_ADMIN_TOKEN` as a Bearer token for service management, reading or changing service template files, Settings, and Prometheus metrics. The token is kept in the active browser tab's memory and is not stored in `localStorage` or `sessionStorage`.

An admin token can also access the read-only Console endpoints.

## Pages

- **Dashboard**: API and MongoDB health, active services, template counts, delivery status, and recent failures.
- **Services**: Create services, reveal a new `cg_live_...` key once, inspect service details, rotate keys, and revoke services. Requires the admin token.
- **WhatsApp**: Meta Cloud API configuration status, Evolution API v2 connection status, provider defaults, and recent WhatsApp deliveries.
- **Templates**: Browse the loaded catalog and validate YAML with an operator session. Reading, saving, and deleting a service's template file requires the admin token. Changes are validated and reloaded immediately.
- **Deliveries**: Browse paginated delivery history and inspect sanitized delivery details. Filters are `service`, `channel`, `status`, and `q`; pagination uses `page` and `page_size`.
- **Logs**: Search the in-memory application log buffer by `level` and `q`, with an optional `limit`. Log fields are filtered through an allowlist.
- **Settings**: View installation paths, operational limits, provider status, and non-secret diagnostics. Requires the admin token.

## Main Console API routes

| Method | Path | Access |
| --- | --- | --- |
| `POST` | `/hedwig/console/api/login` | Public; creates an operator session |
| `POST` | `/hedwig/console/api/logout` | Sends `X-Requested-With: HedwigConsole` |
| `GET` | `/hedwig/console/api/session` | Operator session or admin token |
| `GET` | `/hedwig/console/api/overview` | Operator session or admin token |
| `GET` | `/hedwig/console/api/logs` | Operator session or admin token |
| `GET` | `/hedwig/console/api/templates` | Operator session or admin token |
| `POST` | `/hedwig/console/api/templates/validate` | Operator session or admin token |
| `GET`, `PUT`, `DELETE` | `/hedwig/console/api/templates/{service}` | Admin token |
| `GET` | `/hedwig/console/api/deliveries` | Operator session or admin token |
| `GET` | `/hedwig/console/api/deliveries/{delivery_id}` | Operator session or admin token |
| `GET` | `/hedwig/console/api/settings` | Admin token |

For protected Console routes, a missing or invalid credential returns `401`. An operator session that attempts an admin-only action receives `403`.

## Session and request security

- Sessions use random server-side tokens and expire after 12 hours.
- The session cookie is named `hedwig_session` and uses `HttpOnly` and `SameSite=Lax`. It is marked `Secure` for HTTPS requests or when `X-Forwarded-Proto: https` is present.
- Ten failed sign-in attempts from the same IP address within the five-minute window trigger `429 Too Many Requests` until the window resets.
- Cookie-authenticated requests that change data (`POST`, `PUT`, or `DELETE`) must include `X-Requested-With: HedwigConsole`. The Console sends this header automatically.
- The Console does not receive admin tokens, Console passwords, provider secrets, SMTP passwords, verification codes, or provider message IDs in API responses.
