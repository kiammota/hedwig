# WhatsApp Delivery

Hedwig sends regex-defined verification codes over WhatsApp behind a single `whatsapp` channel supporting two providers:

- **`meta`**: Official **WhatsApp Business Platform (Cloud API)** (`v27.0` by default) using **copy-code authentication templates** only. Recommended for production.
- **`evolution`**: Self-hosted **Evolution API v2** server (`POST /message/sendText/{instance}`) using the **per-instance API key** (`apikey` header). Suited for development, internal tools, and low-volume testing.

> **Honest risk notice:** Evolution API instances connected via QR code use the unofficial WhatsApp Web protocol, which violates Meta's Terms of Service and can lead to number restriction or bans. Keep `evolution_max_per_minute` conservative (default `30`), use a dedicated number for testing, and switch to `meta` for production.

## How it works

1. A consuming service calls `POST /hedwig/send/whatsapp` with `owner`, `to` (E.164 phone number, e.g. `+5511999990001`), and the required `regex` field. Optional fields: `template` (defaults to `"default"`), `locale` (defaults to service `default_locale` or `HEDWIG_DEFAULT_LOCALE`), and `expiration_seconds`.

Example request body:

```json
{
  "owner": "user-1",
  "to": "+5511999990001",
  "regex": "[0-9]{6}"
}
```

The expression must generate a code of 1–15 ASCII alphanumeric characters for WhatsApp delivery. See [Code generation](code-generation.md) for the supported syntax.

2. Hedwig resolves the provider (`meta` or `evolution`) from the template entry in `HEDWIG_TEMPLATES_DIR/<service>.yaml` or installation defaults when `HEDWIG_WHATSAPP_ALLOW_DEFAULTS=true`.
3. Hedwig checks cooldown (`send_cooldown_seconds`), per-recipient hourly cap (`send_max_per_recipient_per_hour`), and (for Evolution) the global per-minute cap (`evolution_max_per_minute`) plus cached connection health.
4. Hedwig generates an ASCII alphanumeric code matching the supplied I-Regexp and stores it, creates a `pending` delivery record, and dispatches the message through the selected provider.
5. On success, Hedwig marks the delivery `accepted` and returns `delivery_id`, `provider` (`"meta"` or `"evolution"`), `sent: true`, `status: "accepted"`, and `expires_at` (never the code).
6. The consuming service can poll `GET /hedwig/deliveries/{delivery_id}` or receive provider webhooks (`POST /hedwig/webhooks/whatsapp` for Meta, `POST /hedwig/webhooks/evolution` for Evolution) to track `sent`, `delivered`, `read`, `failed`, or `reported`.
7. If a `failed` status webhook or Meta `DID_NOT_REQUEST_CODE` button webhook arrives, Hedwig invalidates the stored code only if its generation still matches the delivery's generation.

## Configuration

### Provider selection & installation defaults

| Variable | Default | Notes |
| --- | --- | --- |
| `HEDWIG_WHATSAPP_PROVIDER` | auto | `meta` or `evolution`. Required if both providers are configured simultaneously |
| `HEDWIG_WHATSAPP_ALLOW_DEFAULTS` | `true` | Allows minimal `{owner, to, regex}` requests without per-service YAML files |
| `HEDWIG_DEFAULT_LOCALE` | `en` | Fallback locale (`en` or `pt-BR` built-in messages for Evolution) |

### Meta Cloud API

| Variable | Required for sending | Required for webhooks | Default | Notes |
| --- | --- | --- | --- | --- |
| `HEDWIG_WHATSAPP_ACCESS_TOKEN` | Yes | No | unset | System User permanent token from Meta Business Manager |
| `HEDWIG_WHATSAPP_PHONE_NUMBER_ID` | Yes | No | unset | WhatsApp Business Phone Number ID |
| `HEDWIG_WHATSAPP_WABA_ID` | For `check --online` | No | unset | WhatsApp Business Account ID |
| `HEDWIG_WHATSAPP_APP_SECRET` | No | Yes | unset | Meta App Secret used to verify `X-Hub-Signature-256` |
| `HEDWIG_WHATSAPP_VERIFY_TOKEN` | No | Yes | unset | Secret token matched against `hub.verify_token` |
| `HEDWIG_WHATSAPP_API_VERSION` | No | No | `v27.0` | Graph API version |
| `HEDWIG_WHATSAPP_TIMEOUT_SECONDS` | No | No | `5` | `1`–`8` seconds (fits inside HTTP `WriteTimeout`) |
| `HEDWIG_WHATSAPP_API_BASE_URL` | No | No | `https://graph.facebook.com` | Override for local `fakegraph` testing |
| `HEDWIG_WHATSAPP_META_DEFAULT_TEMPLATE` | No | No | unset | Meta template name used for minimal `{owner, to, regex}` requests |
| `HEDWIG_WHATSAPP_META_DEFAULT_LANGUAGE` | No | No | `en_US` | Meta language code for `HEDWIG_WHATSAPP_META_DEFAULT_TEMPLATE` |
| `HEDWIG_WHATSAPP_META_DEFAULT_CODE_EXPIRATION_MINUTES` | No | No | unset | Optional expiration floor for the default Meta template |

Sending and webhooks are configured independently: if no provider is configured, `POST /hedwig/send/whatsapp` returns `503`; if Meta webhook variables are unset, `/hedwig/webhooks/whatsapp` returns `404`.

### Evolution API v2

| Variable | Required for sending | Required for webhooks | Default | Notes |
| --- | --- | --- | --- | --- |
| `HEDWIG_EVOLUTION_URL` | Yes | No | unset | Base URL of your Evolution API v2 server (`https://`, or `http://` for loopback/private/container hostnames) |
| `HEDWIG_EVOLUTION_API_KEY` | Yes | No | unset | **Per-instance** API key (`apikey` header) — never use the global admin key |
| `HEDWIG_EVOLUTION_INSTANCE` | Yes | No | unset | Evolution instance name (`^[A-Za-z0-9_.-]{1,100}$`) |
| `HEDWIG_EVOLUTION_WEBHOOK_SECRET` | No | Yes | unset | Enables `POST /hedwig/webhooks/evolution` via `X-Hedwig-Webhook-Secret` header |
| `HEDWIG_EVOLUTION_TIMEOUT_SECONDS` | No | No | `5` | `1`–`8` seconds |
| `HEDWIG_EVOLUTION_DELAY_MS` | No | No | `0` | Optional typing/delivery delay sent to Evolution API |

Hedwig polls Evolution's `GET /instance/connectionState/{instance}` in the background and also tracks `CONNECTION_UPDATE` webhooks; when the connection is known to be down, `POST /hedwig/send/whatsapp` fails fast with `503` + `Retry-After` without burning the caller's cooldown.

*Webhook setup note:* Different Evolution API v2.x releases expect either `{enabled, url, events, headers}` or `{webhook: {enabled, url, events, headers}}` on `POST /webhook/set/{instance}`. Include `X-Hedwig-Webhook-Secret: $HEDWIG_EVOLUTION_WEBHOOK_SECRET` in `headers` and subscribe to `MESSAGES_UPDATE` and `CONNECTION_UPDATE`.

## Template catalog

Add a `whatsapp` block under any template in `<service>.yaml` (`provider` defaults to the installation default if omitted):

```yaml
service: gavion
default_locale: pt-BR

templates:
  login:
    whatsapp:
      provider: meta
      pt-BR:
        template_name: gavion_login_code
        language: pt_BR
        code_expiration_minutes: 5
      en:
        template_name: gavion_login_code
        language: en_US
        code_expiration_minutes: 5
```

For `provider: evolution`, `template_name` and `language` are optional; Hedwig composes plain-text verification messages (`en` / `pt-BR`) with the code and expiration.

### Meta template requirements

- Category must be `AUTHENTICATION` with an `OTP` button of `otp_type: COPY_CODE`.
- WhatsApp authentication codes are limited to **15 ASCII alphanumeric characters**. The supplied expression must allow at least one non-empty result of 15 characters or fewer; Hedwig selects only eligible lengths and never truncates a generated value.
- Meta's Cloud API delivers authentication templates only to the user's **primary device**.

## Error handling & ambiguity

- **Recipient unreachable (`422`)**: Meta error codes (`131026`, `131021`, `131030`, `131047`, `131062`) or Evolution non-WhatsApp number errors. Code and cooldown are rolled back.
- **Connection down / throttled (`503` + `Retry-After`)**: Evolution connection down (`ConnectionDown`), Evolution per-minute ceiling (`evolution_max_per_minute`), or Meta rate-limit codes (`130429`, `131048`, `131056`). Code and cooldown are rolled back.
- **Transient / rejected (`502`)**: Other provider failures or timeouts. Hedwig rolls back its stored code and cooldown so the caller can safely retry.

## Validating & testing (`check`, `test-send`, and local simulators)

```bash
# Offline config & template validation
./hedwig check

# Online verification (Meta approved templates + Evolution connectionState)
./hedwig check --online

# Send a test code (000000) without needing MongoDB
./hedwig test-send --to +5511999990001
```

For local end-to-end testing without external Meta or Evolution accounts, `docker-compose.dev.yml` starts both `fakegraph` (`src/api/tools/fakegraph`, port `8088`) and `fakeevolution` (`src/api/tools/fakeevolution`, port `8089`):

```bash
docker compose -f docker-compose.yml -f docker-compose.dev.yml up -d --build
```
