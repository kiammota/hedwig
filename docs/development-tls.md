# Local MongoDB TLS Certificates

The Docker Compose stack requires TLS for MongoDB connections. For local development, the repository includes `scripts/generate-dev-mongo-tls.sh`; the `mongo-tls-init` Compose service runs it automatically before MongoDB starts.

## What the script creates

The script creates a local development certificate authority (CA) and a MongoDB server certificate:

| File | Purpose | Storage |
| --- | --- | --- |
| `ca.pem` | CA certificate used by MongoDB clients to verify the server certificate | `mongo_tls_ca` named volume |
| `server.pem` | MongoDB server private key and certificate bundle | `mongo_tls_server` named volume |

The server certificate includes these subject alternative names (SANs):

- `DNS:mongodb`
- `DNS:hedwig-mongodb`
- `DNS:localhost`
- `IP:127.0.0.1`

The CA private key and intermediate files are created in a temporary directory inside the init container. They are not copied into either named volume. The CA certificate is valid for 365 days, and the server certificate is valid for 90 days. The server private key is stored in `server.pem`, owned by UID/GID `999:999`, with mode `0400`. The public CA certificate has mode `0444`.

## Certificate lifecycle

The script is safe to run more than once. It validates the existing CA and server certificate, their expiry, the certificate chain, the required SANs, and the match between the server private key and certificate. If the pair is valid and has more than 24 hours remaining, it is preserved. If either file is missing or the pair is invalid, a new pair is generated.

Generate certificates as part of the normal first startup:

```bash
docker compose up -d --build
```

To check or repair the certificate pair without deleting volumes:

```bash
docker compose run --rm --no-deps mongo-tls-init
```

To explicitly renew the pair, stop the API, bootstrap job, and MongoDB, run the init service with `MONGO_TLS_FORCE_RENEW=1`, and start the stack again:

```bash
docker compose stop hedwig-api mongo-bootstrap mongodb
docker compose run --rm --no-deps -e MONGO_TLS_FORCE_RENEW=1 mongo-tls-init
docker compose up -d
```

Do not use `docker compose down -v` for certificate renewal. The MongoDB data is stored in a separate named volume and does not need to be removed. The `mongo-bootstrap` job will run again after MongoDB becomes healthy.

## Production deployments

These certificates are self-signed, development-only credentials. They are not intended to establish trust between production services. In production:

1. Use a certificate issued by your organization's trusted CA or an approved certificate-management system.
2. Ensure the server certificate SANs cover the MongoDB hostname used by clients.
3. Mount the server certificate/key bundle and CA certificate as read-only files or volumes.
4. Configure `mongod --tlsCertificateKeyFile` and `mongod --tlsCAFile`, and configure every client to validate the CA.
5. Keep private keys out of the repository, container images, and source control.

The development helper should not be used to provision production certificates.
