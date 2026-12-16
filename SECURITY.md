# Security Policy

## Supported Versions

Security fixes are applied to the current main branch. Run the latest released version.

## Reporting a Vulnerability

Report vulnerabilities privately; do not publish exploit details in an issue.

Email: **kiammota.contato@gmail.com**
Subject: `Hedwig - <short description>`

Include the affected version, impact, and reproducible steps. Do not include production secrets or personal data.

## Security Model

- **Service-scoped API keys:** every consumer has a separate random `hw_live_` credential. The full key is returned only on creation or rotation; MongoDB stores only its SHA-256 digest.
- **Administrative credential:** `HEDWIG_ADMIN_TOKEN` is separate from service keys and is required for `/admin/*` and `/metrics`.
- **Server-derived service identity:** consumers cannot select `service` in code request bodies. The server maps the presented key to an active service and scopes every code operation by `(service, owner)`.
- **Revocation and rotation:** revocation immediately disables the current key. Rotation replaces the digest for an active service and does not reactivate a revoked service.
- **Code-at-rest protection:** MongoDB stores an HMAC-SHA256 digest of each verification code, bound to its service and owner. `HEDWIG_HASH_KEY` is required and must remain stable across restarts. Legacy plaintext records are re-hashed during startup migration.
- **Atomic validation:** a successful validation consumes a code once. Failed attempts are updated atomically; a separate fixed-window counter caps validation failures by service and owner across code generations. Code creation is also rate limited per service and owner. Cleanup is tied to the code generation so a replacement cannot be deleted by an older validation.
- **Cryptographic generation:** codes and service keys use `crypto/rand`.
- **MongoDB protection:** The default Compose stack enables authentication and TLS, keeps the MongoDB port private, and gives the API a separate `readWrite` user restricted to the `hedwig` database. The optional no-TLS Compose override is for local development only.
- **Input validation:** strict JSON decoding rejects unknown fields; configured body, owner, expiration, and RFC 9485 I-Regexp limits are enforced.
- **Expiration:** validation checks `expires_at`; a TTL index provides asynchronous cleanup.
- **Observability:** JSON logs and Prometheus metrics avoid logging API keys or request bodies.

## Deployment Recommendations

1. Keep the HTTP API behind a trusted reverse proxy or private network and use HTTPS for consumer traffic.
2. Use separate MongoDB administrator and application credentials. Generate long random secrets for `HEDWIG_ADMIN_TOKEN`, `MONGO_ROOT_PASSWORD`, and `HEDWIG_MONGO_PASSWORD`.
3. Store consumer API keys in a secret manager. Never commit `.env` or paste keys into logs or tickets.
4. Rotate keys after suspected exposure. Create a replacement credential and update the consumer promptly.
5. Restrict administrative access to operators. Service keys must never be used for `/admin/*` or `/metrics`.
6. Apply rate limiting at the gateway, particularly to code generation and validation endpoints.
7. Back up the MongoDB data volume and the deployment secrets/certificate CA. Do not remove persistent volumes during upgrades.
8. Monitor authentication failures, service-specific traffic, generation errors, and MongoDB health.

## Responsibility Boundaries

Hedwig manages temporary verification codes and service-consumer credentials. User-supplied code formats are restricted to RFC 9485 I-Regexp, compiled to a bounded deterministic automaton, and generated with a cryptographically secure random source. Pattern size, nesting, automaton states, transitions, work, concurrency, and output length are capped to limit resource consumption. It does not manage end-user accounts, passwords, sessions, email/SMS delivery, or application authorization policy. Each consumer must map its `owner` values to its own trusted users/resources and protect its service API key.
