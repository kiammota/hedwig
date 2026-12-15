# Hedwig Kickstart

Get Hedwig running locally in a few minutes with MongoDB, the Web Console, and optional WhatsApp simulation (`fakegraph` + `fakeevolution`).

## 1. Prepare `.env`

```bash
cp .env.example .env
while grep -q 'replace-with-' .env; do
  sed -i "0,/replace-with-[^ ]*/s//$(openssl rand -hex 32)/" .env
done
chmod 600 .env
```

To enable the **Web Console**, uncomment and set both variables in `.env`:

```env
HEDWIG_CONSOLE_USERNAME=admin
HEDWIG_CONSOLE_PASSWORD=choose-a-strong-password
```

## 2. Start the stack

Standard stack (MongoDB with TLS):

```bash
docker compose up -d --build
```

Local stack without MongoDB TLS (set `HEDWIG_MONGO_ENABLE_TLS=false` in `.env`, or use the override file):

```bash
docker compose -f docker-compose.yml -f docker-compose.notls.yml up -d --build
```

Local stack with `fakegraph` + `fakeevolution` (WhatsApp simulators, no Meta or Evolution account required):

```bash
docker compose -f docker-compose.yml -f docker-compose.notls.yml -f docker-compose.dev.yml up -d --build
```

Check health:

```bash
curl http://localhost:3060/hedwig
```

## 3. Open the Web Console

1. Open `http://localhost:3060/hedwig/console` in your browser.
2. Sign in with `HEDWIG_CONSOLE_USERNAME` and `HEDWIG_CONSOLE_PASSWORD`.
3. Go to **Services** -> **Create service** (e.g. `alpha`) and copy the one-time `hw_live_...` API key.

Or create a service with the admin API:

```bash
set -a; source .env; set +a
curl -s -X POST http://localhost:3060/hedwig/admin/services \
  -H "Authorization: Bearer $HEDWIG_ADMIN_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"service":"alpha","description":"My App"}'
```

## 4. Create, send, and validate a code

```bash
export API_KEY="hw_live_..."

# Create a six-character numeric code for user-1
curl -s -X POST http://localhost:3060/hedwig \
  -H "Authorization: Bearer $API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"owner":"user-1","regex":"[0-9]{6}"}'

# Or generate and send directly over WhatsApp (when provider + defaults are configured)
curl -s -X POST http://localhost:3060/hedwig/send/whatsapp \
  -H "Authorization: Bearer $API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"owner":"user-1","to":"+5511999990001","regex":"[0-9]{6}"}'

# Validate and consume the code
curl -s -X POST http://localhost:3060/hedwig/validate \
  -H "Authorization: Bearer $API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"owner":"user-1","code":"123456"}'
```

## 5. Next steps

- Import `bruno/` into Bruno and select the `local` environment to test all endpoints.
- Read [Web Console](console.md) for console pages and security details.
- Read [Email delivery](email-delivery.md) or [WhatsApp delivery](whatsapp-delivery.md) to configure providers and templates.
