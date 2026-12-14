# WhatsApp Delivery

Hedwig sends numeric verification codes over WhatsApp using Meta's official **WhatsApp Business Platform (Cloud API)** (`v27.0` by default). It uses **copy-code authentication templates** only—no one-tap/zero-tap Android handshakes, no third-party aggregators, and no unofficial libraries.

## How it works

1. A consuming service calls `POST /codegen/send/whatsapp` with `owner`, `to` (E.164 phone number, e.g. `+5511999990001`), `digits` (`6`–`15`), `template`, and optional `locale` and `expiration_seconds`.
2. Hedwig resolves the WhatsApp template entry for `(service, template, locale)` from disk (`HEDWIG_TEMPLATES_DIR/<service>.yaml`).
3. Hedwig enforces expiration alignment (`expiration_seconds` must be at least `code_expiration_minutes * 60` when declared), checks per-owner cooldown and per-recipient hourly limits, generates and stores the code, creates a `pending` delivery record, and calls Meta's `POST /{api_version}/{phone_number_id}/messages` endpoint.
4. On `200 OK`, Hedwig marks the delivery `accepted` and returns `delivery_id`, `sent: true`, `status: "accepted"`, and `expires_at` (never the code).
5. The consuming service can poll `GET /codegen/deliveries/{delivery_id}` or rely on Meta webhooks (`POST /webhooks/whatsapp`) to track `sent`, `delivered`, `read`, `failed`, or `reported`.
6. If Meta sends a `failed` status webhook or a `DID_NOT_REQUEST_CODE` button webhook, Hedwig deletes the stored code only if its generation still matches the delivery's generation.

## Configuration

Hedwig uses a single WhatsApp Business sender per installation.

| Variable | Required for sending | Required for webhooks | Default | Notes |
| --- | --- | --- | --- | --- |
| `HEDWIG_WHATSAPP_ACCESS_TOKEN` | Yes | No | unset | System User permanent token from Meta Business Manager |
| `HEDWIG_WHATSAPP_PHONE_NUMBER_ID` | Yes | No | unset | WhatsApp Business Phone Number ID |
| `HEDWIG_WHATSAPP_WABA_ID` | For `check --online` | No | unset | WhatsApp Business Account ID |
| `HEDWIG_WHATSAPP_APP_SECRET` | No | Yes | unset | Meta App Secret used to verify `X-Hub-Signature-256` |
| `HEDWIG_WHATSAPP_WEBHOOK_VERIFY_TOKEN` | No | Yes | unset | Secret token matched against `hub.verify_token` |
| `HEDWIG_WHATSAPP_API_VERSION` | No | No | `v27.0` | Graph API version |
| `HEDWIG_WHATSAPP_TIMEOUT_SECONDS` | No | No | `8` | Maximum `8` seconds to fit inside the HTTP server's 10-second `WriteTimeout` |
| `HEDWIG_WHATSAPP_API_BASE_URL` | No | No | `https://graph.facebook.com` | Override for local `fakegraph` testing |

Sending and webhooks are configured independently: if sending variables are unset, `POST /codegen/send/whatsapp` returns `503`; if webhook variables are unset, `/webhooks/whatsapp` returns `404`.

## Template catalog

Add a `whatsapp` block under any template in `<service>.yaml`:

```yaml
service: gavion
default_locale: pt-BR

templates:
  login:
    whatsapp:
      pt-BR:
        template_name: gavion_login_code
        language: pt_BR
        code_expiration_minutes: 5
      en:
        template_name: gavion_login_code
        language: en_US
        code_expiration_minutes: 5
```

- `template_name`: Meta-approved template name (`[a-z0-9_]{1,512}`).
- `language`: Meta template language code (e.g. `en_US`, `pt_BR`).
- `code_expiration_minutes` (optional): `1` to `90`. When set, Hedwig rejects requests whose `expiration_seconds` is shorter than `code_expiration_minutes * 60` with `400`.

### Meta template requirements

- Category must be `AUTHENTICATION` with an `OTP` button of `otp_type: COPY_CODE`.
- Authentication codes on WhatsApp are limited to **15 characters** (`digits` up to `15`).
- Meta's Cloud API delivers authentication templates only to the user's **primary device** (linked devices security is enabled by default).
- You can configure `message_send_ttl_seconds` (`30`–`900` seconds, or `-1` for 30 days) on the template in Meta to drop stale messages before delivery.

## Error handling & ambiguity

- **Recipient unreachable (`422`)**: Meta error codes such as `131026`, `131021`, `131030`, `131047`, `131062` (BSUID rejected). Code and cooldown are rolled back.
- **Provider throttled (`503` + `Retry-After`)**: Meta rate-limit codes (`130429`, `131048`, `131056`, etc.). Code and cooldown are rolled back.
- **Transient / rejected (`502`)**: Other Meta failures or timeouts.
  - **Timeout note**: If the Graph API request times out after Hedwig's HTTP client deadline, Meta may still have accepted the message; Hedwig rolls back its stored code and cooldown so the caller can safely request a fresh code.

## Validating templates (`check --online`)

Validate local YAML files offline:

```bash
docker compose run --rm --no-deps hedwig-api ./hedwig check
```

Verify every referenced WhatsApp template against Meta's Graph API (`GET /{WABA_ID}/message_templates`):

```bash
docker compose run --rm --no-deps hedwig-api ./hedwig check --online
```

`--online` checks that each template exists, is `APPROVED`, has `AUTHENTICATION` category, uses a `COPY_CODE` OTP button, and warns if `message_send_ttl_seconds` exceeds `code_expiration_minutes * 60`.

## Local testing with `fakegraph`

`docker-compose.dev.yml` starts a stdlib-only Meta Graph API fake (`src/tools/fakegraph`) that validates copy-code payloads, records sent messages (`GET /_fake/messages`), and dispatches signed webhooks to `hedwig-api`:

```bash
docker compose -f docker-compose.yml -f docker-compose.dev.yml up -d --build
```

Use `X-Hedwig-Fake-Scenario` on `POST /codegen/send/whatsapp` (or `POST http://127.0.0.1:8088/_fake/scenario`) to simulate `recipient_error`, `throttled`, `transient`, `timeout`, `webhook_failed`, `webhook_reported`, or `webhook_out_of_order`.
