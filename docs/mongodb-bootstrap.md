# MongoDB Setup

The Docker Compose stack starts a private `mongo:8.0` service. MongoDB is not published to the host. The stack uses two MongoDB accounts:

- A **MongoDB administrator**, used only by MongoDB's initialization, the health check, and the bootstrap job.
- A **Hedwig application user**, created in the `hedwig` database with the `readWrite` role. The API uses this account.

The `mongo-bootstrap` service runs `scripts/bootstrap-mongo.sh` after MongoDB is healthy. It creates or updates the application user and verifies that the application credentials work before the API starts.

## Credentials

| Variable | Default | Used by |
| --- | --- | --- |
| `MONGO_ROOT_USERNAME` | `HEDWIG_MONGO_USER`, then `hedwig` | MongoDB administrator account |
| `MONGO_ROOT_PASSWORD` | `HEDWIG_MONGO_PASSWORD`, then the root username | MongoDB administrator account |
| `HEDWIG_MONGO_USER` | `hedwig` | Hedwig application account |
| `HEDWIG_MONGO_PASSWORD` | `HEDWIG_MONGO_USER` | Hedwig application account |

Set four independent values for a new production deployment. Use a URL-safe application username and password because Compose builds the API connection string from them. The quick-start command generates hexadecimal passwords, which are safe to use in a URI. Do not use the fallback values outside local development. The administrator credentials are not passed to the API container.

The API's generated Compose connection string uses `authSource=hedwig`. If you set `MONGODB_URI` yourself, use the application account and the `hedwig` authentication database (unless you intentionally use a different MongoDB setup).

## Existing MongoDB volumes

MongoDB reads `MONGO_INITDB_ROOT_USERNAME` and `MONGO_INITDB_ROOT_PASSWORD` only when it initializes an empty `mongodb_data` volume. Changing `MONGO_ROOT_USERNAME` or `MONGO_ROOT_PASSWORD` in `.env` does not change an existing administrator account.

For an existing installation created by an older Hedwig Compose file, the old `HEDWIG_MONGO_USER` and `HEDWIG_MONGO_PASSWORD` values were also the MongoDB administrator credentials. Set `MONGO_ROOT_USERNAME` and `MONGO_ROOT_PASSWORD` to those exact existing values before changing the application credentials.

If you leave `MONGO_ROOT_*` unset, Compose keeps using `HEDWIG_MONGO_*` as the administrator credentials for backward compatibility. In that mode, do not change `HEDWIG_MONGO_USER` or `HEDWIG_MONGO_PASSWORD`: changing them would also change the credentials used by the health check and bootstrap job to access the administrator account.

After setting explicit `MONGO_ROOT_*` values, the bootstrap job can create or update the application account when `HEDWIG_MONGO_USER` or `HEDWIG_MONGO_PASSWORD` changes. Do not change the root credentials until you have updated the administrator account inside MongoDB. Do not remove `mongodb_data` to rotate credentials; `docker compose down -v` permanently deletes the database volume.
