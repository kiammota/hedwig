# Dedicated MongoDB Setup

The Docker Compose stack provisions a dedicated `mongo:8.0` instance exclusively for Hedwig using MongoDB's native `MONGO_INITDB_ROOT_USERNAME` and `MONGO_INITDB_ROOT_PASSWORD` initialization.

## Credentials

| Variable | Default | Notes |
| --- | --- | --- |
| `HEDWIG_MONGO_USER` | `hedwig` | Dedicated MongoDB username for Hedwig (authenticated against `admin`) |
| `HEDWIG_MONGO_PASSWORD` | Same as `HEDWIG_MONGO_USER` | Dedicated MongoDB password; set a strong secret in production |

## Existing volumes

MongoDB only reads `MONGO_INITDB_ROOT_*` when initializing an empty `mongodb_data` volume. If you change `HEDWIG_MONGO_USER` or `HEDWIG_MONGO_PASSWORD` after the first boot, update the user inside MongoDB or recreate the volume intentionally (`docker compose down -v`, which deletes persisted data).
