# MongoDB User Bootstrap

The Docker Compose stack uses `scripts/bootstrap-mongo.sh` to create and verify the MongoDB users required by Hedwig API. The script is mounted read-only into the one-shot `mongo-bootstrap` container and runs after the MongoDB container has started.

## Users created

| User | Authentication database | Permissions |
| --- | --- | --- |
| `MONGO_ROOT_USERNAME` | `admin` | MongoDB `root` role; used only for administration and provisioning |
| `HEDWIG_MONGO_USER` | `hedwig` | `readWrite` on `hedwig` only; used by Hedwig API |

The bootstrap container shares the MongoDB network namespace and connects through `localhost`. On a fresh data volume, MongoDB's localhost exception allows the script to create the first administrator. It then authenticates as that administrator, creates or updates the application user, and verifies the application credentials.

## Idempotency and existing data

The script can run on every Compose startup:

- If the configured administrator credentials work, it reuses that administrator.
- If no administrator exists yet, it attempts first-user creation through the localhost exception.
- If an administrator already exists but the configured credentials are wrong, bootstrap fails instead of silently changing or replacing existing access.
- The application user is created when missing, or updated to match the configured application password and least-privilege role.

The script does not delete databases, users, or Docker volumes. Do not use `docker compose down -v` as a troubleshooting step unless you intentionally want to delete persistent data.

## Troubleshooting

Inspect the bootstrap output with:

```bash
docker compose logs --no-color mongo-bootstrap
```

The script logs progress messages only; it does not print environment variables or passwords. If bootstrap reports that administrator authentication failed, verify `MONGO_ROOT_USERNAME` and `MONGO_ROOT_PASSWORD` against the existing MongoDB data volume. Do not replace the volume to work around a credential mismatch.
