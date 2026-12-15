# Email Delivery

Hedwig sends plain-text verification codes through an operator-configured SMTP server. It does not act as an email provider, manage bounce webhooks, or accept arbitrary message bodies through the HTTP API.

## How it works

1. A consuming service calls `POST /hedwig/send/email` with `owner`, `to`, `regex`, `template`, optional `locale`, and `variables`.
2. Hedwig resolves the template for the authenticated `service` from disk (`HEDWIG_TEMPLATES_DIR/<service>.yaml`).
3. Hedwig generates a code that matches the supplied RFC 9485 I-Regexp, renders the subject and plain-text body, checks the per-owner cooldown and per-recipient hourly cap, stores the code, and sends the message over SMTP.
4. On `200 OK`, Hedwig returns `sent: true` and `expires_at` without returning the code. `sent: true` means the SMTP server accepted the message for delivery, not that it reached the recipient's inbox.
5. If SMTP delivery fails (`502 Bad Gateway`), Hedwig deletes the stored code (only if its generation still matches) and releases the owner cooldown so the caller can retry.
6. The end user submits the code to the consuming service, which verifies it via `POST /hedwig/validate`.

The `regex` field is required. For example, `"regex":"[A-Z0-9]{4}-[A-Z0-9]{4}"` generates a nine-character code including the hyphen. Generated codes contain 1–256 printable ASCII characters (U+0021–U+007E, without spaces). The expression is matched as a complete string; it is not a search pattern. See [Code generation](code-generation.md) for the supported syntax and limits.

## SMTP provider configuration

SMTP settings use the `HEDWIG_SMTP_*` environment variables. For Docker Compose, set them in `.env`; the Compose file passes them to the API container. SMTP settings do not belong in `hedwig.toml`.

| Variable | Default | Notes |
| --- | --- | --- |
| `HEDWIG_SMTP_HOST` | unset | Required to enable email delivery. If unset, `POST /hedwig/send/email` returns `503`. |
| `HEDWIG_SMTP_PORT` | `587` | Standard ports: `587` (`starttls`), `465` (`tls`), `25` or `1025` (`none`). |
| `HEDWIG_SMTP_SECURITY` | `starttls` | `starttls` (explicit TLS), `tls` (implicit TLS/SMTPS), or `none` (unencrypted, local/trusted relay only). |
| `HEDWIG_SMTP_USERNAME` | unset | Optional SMTP auth username. Must be paired with `HEDWIG_SMTP_PASSWORD` and cannot be used with `none`. |
| `HEDWIG_SMTP_PASSWORD` | unset | Optional SMTP auth password. |
| `HEDWIG_SMTP_FROM_ADDRESS` | unset | Required when `HEDWIG_SMTP_HOST` is set. Plain address only (display name comes from the template `from_name`). |
| `HEDWIG_SMTP_TIMEOUT_SECONDS` | `5` | Maximum `8`. Keeps SMTP attempts inside the HTTP server's 10-second `WriteTimeout`. |

Certificate verification is always enforced for `starttls` and `tls`. The container image includes system CA certificates.

## Templates

Templates live on disk in `HEDWIG_TEMPLATES_DIR` (`/etc/hedwig/templates` in Docker Compose, backed by the writable `./templates` bind mount; default on bare-metal is `<UserConfigDir>/hedwig/templates/`).

- One file per service, named `<service>.yaml` or `<service>.yml`.
- The Hedwig process must be able to write to the templates directory. Docker runs as the non-root `appuser`; ensure the host directory permissions allow the container to create and replace files.
- `templates/example.yaml.dist` and dotfiles are ignored by the loader.
- An admin token is required to create, edit, or delete service template files in the Web Console. An operator session can validate YAML without saving it. Saved files are validated and the active catalog is reloaded immediately, without restarting the API.
- Changes made directly on disk outside the console are loaded on the next process start.

### Schema and limits

```yaml
service: gavion
default_locale: pt-BR

templates:
  login:
    variables: [name]
    email:
      pt-BR:
        from_name: Gavion
        subject: Seu código de acesso
        text: |-
          Olá {{.name}},

          Seu código é {{.code}}.
          Ele expira em {{.expires_in_minutes}} minutos.

          Se você não solicitou, ignore esta mensagem.
```

- Unknown fields (such as `sms`) are rejected at startup.
- **Reserved variables** (supplied automatically, cannot be declared): `code`, `expires_in_minutes` (rounded up), `expires_at` (RFC 3339 UTC), and `service`.
- **Locale resolution**: exact match on `locale` if provided, otherwise `default_locale`, else `400`.
- **Rendering limits**: `from_name` up to 100 characters (single line), `subject` up to 200 characters (single line), `text` up to 10,000 characters and must include `{{.code}}`, request `variables` up to 20 keys and 256 characters per value without control characters.

## Rate limiting

Configure limits under `[limits]` in `hedwig.toml`:

- `send_cooldown_seconds` (default `60`): minimum interval between sends for the same `(service, owner, channel)`.
- `send_max_per_recipient_per_hour` (default `5`): maximum sends per `(service, recipient)` per UTC hour. Recipient addresses are stored as SHA-256 hashes, never in plaintext.

Rate-limited requests return `429 Too Many Requests` with a `Retry-After` header and `retry_after_seconds` in the JSON body, and never overwrite an active code.

## Validating configuration (`check`)

Run `check` before deploying or after editing templates to validate `hedwig.toml`, all template files, and delivery environment variables without starting the server or connecting to MongoDB:

```bash
docker compose run --rm --no-deps --entrypoint ./hedwig hedwig-api check
```
