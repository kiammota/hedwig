#!/bin/sh
# Provision the MongoDB users required by Hedwig API.
# This script runs in the MongoDB network namespace so localhost exception
# can be used to create the first administrative user on a fresh data volume.
set -eu

: "${MONGO_ROOT_USERNAME:?MONGO_ROOT_USERNAME must be set}"
: "${MONGO_ROOT_PASSWORD:?MONGO_ROOT_PASSWORD must be set}"
: "${CODEGEN_MONGO_USER:?CODEGEN_MONGO_USER must be set}"
: "${CODEGEN_MONGO_PASSWORD:?CODEGEN_MONGO_PASSWORD must be set}"

MONGO_TLS=${MONGO_TLS:-true}
CA_FILE=${MONGO_TLS_CA_FILE:-/certs/ca.pem}
MONGO_HOST=${MONGO_HOST:-localhost}
MONGO_PORT=${MONGO_PORT:-27017}
MONGO_ADDRESS="${MONGO_HOST}:${MONGO_PORT}"

log() {
  printf '%s\n' "[mongo-bootstrap] $*"
}

fail() {
  printf '%s\n' "[mongo-bootstrap] ERROR: $*" >&2
  exit 1
}

command -v mongosh >/dev/null 2>&1 || fail "mongosh is not installed."

if [ "$MONGO_TLS" = "true" ]; then
  [ -r "$CA_FILE" ] || fail "MongoDB CA certificate not found or unreadable: $CA_FILE"
  mongosh_conn() {
    mongosh --quiet --tls --tlsCAFile "$CA_FILE" --host "$MONGO_ADDRESS" "$@"
  }
  log "Waiting for MongoDB to accept TLS connections..."
else
  mongosh_conn() {
    mongosh --quiet --host "$MONGO_ADDRESS" "$@"
  }
  log "Waiting for MongoDB to accept connections (TLS disabled)..."
fi

attempt=0
while ! mongosh_conn --eval 'db.adminCommand({ ping: 1 }).ok' >/dev/null 2>&1 \
  && ! mongosh_conn \
    --username "$MONGO_ROOT_USERNAME" \
    --password "$MONGO_ROOT_PASSWORD" \
    --authenticationDatabase admin \
    --eval 'db.adminCommand({ ping: 1 }).ok' >/dev/null 2>&1; do
  attempt=$((attempt + 1))
  [ "$attempt" -lt 90 ] || fail "MongoDB did not become ready within 180 seconds."
  sleep 2
done

if mongosh_conn \
  --username "$MONGO_ROOT_USERNAME" \
  --password "$MONGO_ROOT_PASSWORD" \
  --authenticationDatabase admin \
  --eval 'db.adminCommand({ ping: 1 }).ok' >/dev/null 2>&1; then
  log "The configured MongoDB administrator already exists and authenticated successfully."
else
  log "No working administrator credentials were found; attempting first-user creation."
  mongosh_conn --eval '
    const admin = db.getSiblingDB("admin");
    admin.createUser({
      user: process.env.MONGO_ROOT_USERNAME,
      pwd: process.env.MONGO_ROOT_PASSWORD,
      roles: [{ role: "root", db: "admin" }]
    });
  '
  log "Created the initial MongoDB administrator."
fi

log "Ensuring the Hedwig application user exists with the required permissions..."
mongosh_conn \
  --username "$MONGO_ROOT_USERNAME" \
  --password "$MONGO_ROOT_PASSWORD" \
  --authenticationDatabase admin \
  --eval '
    const appDb = db.getSiblingDB("codegen-codes");
    const username = process.env.CODEGEN_MONGO_USER;
    const password = process.env.CODEGEN_MONGO_PASSWORD;
    const roles = [{ role: "readWrite", db: "codegen-codes" }];

    if (appDb.getUser(username) === null) {
      appDb.createUser({ user: username, pwd: password, roles });
    } else {
      appDb.updateUser(username, { pwd: password, roles });
    }
  '

log "Verifying the Hedwig application credentials..."
mongosh_conn \
  --username "$CODEGEN_MONGO_USER" \
  --password "$CODEGEN_MONGO_PASSWORD" \
  --authenticationDatabase codegen-codes \
  --eval 'quit(db.runCommand({ ping: 1 }).ok === 1 ? 0 : 1)'

log "MongoDB users are ready."
