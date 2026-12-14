# Variáveis de Ambiente (`.env`)

Referência completa de todas as variáveis de ambiente aceitas pelo Hedwig e pelo `docker-compose.yml`.

## Servidor e Autenticação

| Variável | Obrigatória | Padrão | Descrição |
| --- | --- | --- | --- |
| `HEDWIG_ADMIN_TOKEN` | Sim | — | Token Bearer administrativo (mínimo de 32 caracteres) usado nas rotas `/admin/*`, `/metrics` e para acesso direto à API do console. |
| `HEDWIG_ADDR` | Não | `:3060` | Endereço e porta em que o servidor HTTP escuta. |
| `HEDWIG_BUILD_TYPE` | Não | `release` | Modo de execução: `dev` libera `GET /hedwig/swagger` (Swagger UI) e `GET /hedwig/swagger/openapi.yaml` sem autenticação; `release` remove essas rotas. |
| `MONGODB_URI` | Sim (fora do Compose) | Gerado no Compose | String de conexão do MongoDB. No `docker-compose.yml`, é montada automaticamente a partir de `HEDWIG_MONGO_USER`, `HEDWIG_MONGO_PASSWORD` e `HEDWIG_MONGO_ENABLE_TLS` caso não seja informada. |
| `HEDWIG_CONFIG` | Não | `$XDG_CONFIG_HOME/hedwig/hedwig.toml` | Caminho explícito para o arquivo de configuração `hedwig.toml`. |
| `HEDWIG_TEMPLATES_DIR` | Não | `/etc/hedwig/templates` (Docker) | Diretório onde ficam os arquivos YAML de templates de mensagens por serviço. |
| `HEDWIG_DEFAULT_LOCALE` | Não | `en` | Idioma padrão usado na seleção de templates quando o cliente não envia `locale` (ex.: `pt-BR`, `en`). |

## MongoDB (Docker Compose)

| Variável | Obrigatória | Padrão | Descrição |
| --- | --- | --- | --- |
| `HEDWIG_MONGO_USER` | Não | `hedwig` | Usuário administrador criado no MongoDB dedicado do Compose e usado pelo `hedwig-api`. |
| `HEDWIG_MONGO_PASSWORD` | Não | Igual a `HEDWIG_MONGO_USER` | Senha do usuário do MongoDB no Compose. |
| `HEDWIG_MONGO_ENABLE_TLS` | Não | `true` | Define se o MongoDB no Compose exige TLS (`true` gera certificados de desenvolvimento automaticamente; `false` desabilita TLS). |

## Web Console (`/`)

| Variável | Obrigatória | Padrão | Descrição |
| --- | --- | --- | --- |
| `HEDWIG_CONSOLE_USERNAME` | Não | — | Usuário de login do Web Console. Deve ser definido junto com `HEDWIG_CONSOLE_PASSWORD` para habilitar o login na interface web. |
| `HEDWIG_CONSOLE_PASSWORD` | Não | — | Senha de login do Web Console (obrigatória se `HEDWIG_CONSOLE_USERNAME` estiver definido). |

## Entrega por E-mail (SMTP)

| Variável | Obrigatória | Padrão | Descrição |
| --- | --- | --- | --- |
| `HEDWIG_SMTP_HOST` | Não | — | Hostname do servidor SMTP. Quando definido, habilita o envio de códigos por e-mail. |
| `HEDWIG_SMTP_FROM_ADDRESS` | Sim (se `HEDWIG_SMTP_HOST` estiver definido) | — | Endereço de e-mail remetente (`From`). |
| `HEDWIG_SMTP_PORT` | Não | `587` | Porta do servidor SMTP (`1` a `65535`). |
| `HEDWIG_SMTP_SECURITY` | Não | `starttls` | Modo de segurança SMTP: `starttls`, `tls` ou `none`. |
| `HEDWIG_SMTP_USERNAME` | Não | — | Usuário de autenticação SMTP (deve ser usado junto com `HEDWIG_SMTP_PASSWORD` e não pode ser usado com `HEDWIG_SMTP_SECURITY=none`). |
| `HEDWIG_SMTP_PASSWORD` | Não | — | Senha de autenticação SMTP. |
| `HEDWIG_SMTP_TIMEOUT_SECONDS` | Não | `5` | Timeout das operações SMTP em segundos (`1` a `8`). |

## WhatsApp — Seleção de Provedor

| Variável | Obrigatória | Padrão | Descrição |
| --- | --- | --- | --- |
| `HEDWIG_WHATSAPP_PROVIDER` | Não | Automático | Provedor padrão de WhatsApp quando apenas um não puder ser inferido: `meta` ou `evolution`. Obrigatório se ambos estiverem configurados ao mesmo tempo. |
| `HEDWIG_WHATSAPP_ALLOW_DEFAULTS` | Não | `true` | Quando `true`, permite usar configurações padrão da instalação quando o serviço não possui template específico de WhatsApp. |

## WhatsApp — Meta Cloud API

| Variável | Obrigatória | Padrão | Descrição |
| --- | --- | --- | --- |
| `HEDWIG_WHATSAPP_ACCESS_TOKEN` | Não | — | Token de acesso da Meta Graph API (deve ser definido junto com `HEDWIG_WHATSAPP_PHONE_NUMBER_ID`). |
| `HEDWIG_WHATSAPP_PHONE_NUMBER_ID` | Não | — | ID do número de telefone remetente na Meta Cloud API. |
| `HEDWIG_WHATSAPP_WABA_ID` | Não | — | ID da conta WhatsApp Business (WABA), usado para diagnóstico no console. |
| `HEDWIG_WHATSAPP_APP_SECRET` | Não | — | App Secret da Meta usado para validar assinatura HMAC dos webhooks (deve ser definido junto com `HEDWIG_WHATSAPP_VERIFY_TOKEN`). |
| `HEDWIG_WHATSAPP_VERIFY_TOKEN` | Não | — | Token de verificação do desafio `GET /webhooks/whatsapp` da Meta. |
| `HEDWIG_WHATSAPP_API_VERSION` | Não | `v27.0` | Versão da Meta Graph API. |
| `HEDWIG_WHATSAPP_API_BASE_URL` | Não | `https://graph.facebook.com` | URL base da Graph API (deve usar `https`, exceto hosts loopback para testes). |
| `HEDWIG_WHATSAPP_TIMEOUT_SECONDS` | Não | `5` | Timeout das chamadas à Meta Graph API em segundos (`1` a `8`). |
| `HEDWIG_WHATSAPP_META_DEFAULT_TEMPLATE` | Não | — | Nome do template padrão de autenticação da Meta usado quando `HEDWIG_WHATSAPP_ALLOW_DEFAULTS=true`. |
| `HEDWIG_WHATSAPP_META_DEFAULT_LANGUAGE` | Não | `en_US` | Código de idioma do template padrão da Meta (ex.: `pt_BR`, `en_US`). |
| `HEDWIG_WHATSAPP_META_DEFAULT_CODE_EXPIRATION_MINUTES` | Não | — | Tempo de expiração em minutos exibido no template padrão da Meta (inteiro positivo). |

## WhatsApp — Evolution API v2

| Variável | Obrigatória | Padrão | Descrição |
| --- | --- | --- | --- |
| `HEDWIG_EVOLUTION_URL` | Não | — | URL base da instância Evolution API (`https`, ou `http` apenas para loopback, IP privado ou hostname local). Deve ser definida junto com `HEDWIG_EVOLUTION_API_KEY` e `HEDWIG_EVOLUTION_INSTANCE`. |
| `HEDWIG_EVOLUTION_API_KEY` | Não | — | Chave de API (`apikey`) da Evolution API. |
| `HEDWIG_EVOLUTION_INSTANCE` | Não | — | Nome da instância na Evolution API (`^[A-Za-z0-9_.-]{1,100}$`). |
| `HEDWIG_EVOLUTION_WEBHOOK_SECRET` | Não | — | Segredo esperado para autenticar webhooks recebidos em `POST /webhooks/evolution`. |
| `HEDWIG_EVOLUTION_TIMEOUT_SECONDS` | Não | `5` | Timeout das chamadas à Evolution API em segundos (`1` a `8`). |
| `HEDWIG_EVOLUTION_DELAY_MS` | Não | `0` | Atraso opcional em milissegundos enviado à Evolution API antes do disparo (`>= 0`). |
