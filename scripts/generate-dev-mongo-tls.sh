#!/bin/sh
# Generate a local development CA and a MongoDB TLS server certificate.
# The CA private key is kept only in a temporary directory and is never persisted.
set -eu

CA_DIR=${MONGO_TLS_CA_DIR:-/ca}
SERVER_DIR=${MONGO_TLS_SERVER_DIR:-/server}
CA_CERT="$CA_DIR/ca.pem"
SERVER_PEM="$SERVER_DIR/server.pem"
SERVER_UID=${MONGO_TLS_SERVER_UID:-999}
SERVER_GID=${MONGO_TLS_SERVER_GID:-999}
FORCE_RENEW=${MONGO_TLS_FORCE_RENEW:-0}

log() {
  printf '%s\n' "[mongo-tls-init] $*"
}

fail() {
  printf '%s\n' "[mongo-tls-init] ERROR: $*" >&2
  exit 1
}

case "$FORCE_RENEW" in
  0|1) ;;
  *) fail "MONGO_TLS_FORCE_RENEW must be 0 or 1 (received: $FORCE_RENEW)" ;;
esac

if ! command -v openssl >/dev/null 2>&1; then
  if command -v apk >/dev/null 2>&1; then
    log "Installing OpenSSL in the temporary Alpine init container..."
    apk add --no-cache openssl
  else
    fail "OpenSSL is required but was not found. Install OpenSSL and run this script again."
  fi
fi

mkdir -p "$CA_DIR" "$SERVER_DIR"
umask 077
TMP_DIR=$(mktemp -d "${TMPDIR:-/tmp}/hedwig-mongo-tls.XXXXXX")
CA_TMP="$CA_DIR/.ca.pem.$$"
SERVER_TMP="$SERVER_DIR/.server.pem.$$"

cleanup() {
  rm -rf "$TMP_DIR"
  rm -f "$CA_TMP" "$SERVER_TMP"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

existing_certificate_is_valid() {
  [ -s "$CA_CERT" ] && [ -s "$SERVER_PEM" ] || return 1

  openssl x509 -in "$CA_CERT" -noout >/dev/null 2>&1 || return 1
  openssl x509 -in "$CA_CERT" -checkend 86400 -noout >/dev/null 2>&1 || return 1
  openssl x509 -in "$SERVER_PEM" -noout >/dev/null 2>&1 || return 1
  openssl x509 -in "$SERVER_PEM" -checkend 86400 -noout >/dev/null 2>&1 || return 1
  openssl pkey -in "$SERVER_PEM" -noout >/dev/null 2>&1 || return 1
  openssl verify -CAfile "$CA_CERT" "$SERVER_PEM" >/dev/null 2>&1 || return 1
  openssl x509 -in "$SERVER_PEM" -noout -checkhost mongodb >/dev/null 2>&1 || return 1
  openssl x509 -in "$SERVER_PEM" -noout -checkhost hedwig-mongodb >/dev/null 2>&1 || return 1
  openssl x509 -in "$SERVER_PEM" -noout -checkhost localhost >/dev/null 2>&1 || return 1
  openssl x509 -in "$SERVER_PEM" -noout -checkip 127.0.0.1 >/dev/null 2>&1 || return 1

  openssl pkey -in "$SERVER_PEM" -pubout -out "$TMP_DIR/server-key.pub" >/dev/null 2>&1 || return 1
  openssl x509 -in "$SERVER_PEM" -pubkey -noout > "$TMP_DIR/server-cert.pub" 2>/dev/null || return 1
  cmp -s "$TMP_DIR/server-key.pub" "$TMP_DIR/server-cert.pub" || return 1

  return 0
}

if [ "$FORCE_RENEW" = "0" ] && existing_certificate_is_valid; then
  log "An existing valid MongoDB development certificate was found; keeping it."
  exit 0
fi

if [ "$FORCE_RENEW" = "1" ]; then
  log "Forced certificate renewal requested."
else
  log "No complete, valid certificate pair was found; generating a new pair."
fi

# Keep the CA private key and all intermediate files outside the named volumes.
openssl req -quiet -x509 -newkey rsa:3072 -nodes -sha256 -days 365 \
  -keyout "$TMP_DIR/ca.key" \
  -out "$TMP_DIR/ca.pem" \
  -subj "/CN=Hedwig MongoDB Development CA" \
  -addext "basicConstraints=critical,CA:TRUE" \
  -addext "keyUsage=critical,keyCertSign,cRLSign"

openssl req -quiet -new -newkey rsa:3072 -nodes -sha256 \
  -keyout "$TMP_DIR/server.key" \
  -out "$TMP_DIR/server.csr" \
  -subj "/CN=mongodb"

cat > "$TMP_DIR/server.ext" <<'CERT_EXT'
subjectAltName=DNS:mongodb,DNS:hedwig-mongodb,DNS:localhost,IP:127.0.0.1
basicConstraints=critical,CA:FALSE
keyUsage=critical,digitalSignature,keyEncipherment
extendedKeyUsage=serverAuth
CERT_EXT

openssl x509 -req -sha256 -days 90 \
  -in "$TMP_DIR/server.csr" \
  -CA "$TMP_DIR/ca.pem" \
  -CAkey "$TMP_DIR/ca.key" \
  -CAcreateserial \
  -out "$TMP_DIR/server.crt" \
  -extfile "$TMP_DIR/server.ext"

cat "$TMP_DIR/server.key" "$TMP_DIR/server.crt" > "$TMP_DIR/server.pem"

# Validate the generated pair before publishing either file to the volumes.
openssl verify -CAfile "$TMP_DIR/ca.pem" "$TMP_DIR/server.crt" >/dev/null
openssl x509 -in "$TMP_DIR/server.crt" -noout -checkhost mongodb >/dev/null
openssl x509 -in "$TMP_DIR/server.crt" -noout -checkhost hedwig-mongodb >/dev/null
openssl x509 -in "$TMP_DIR/server.crt" -noout -checkhost localhost >/dev/null
openssl x509 -in "$TMP_DIR/server.crt" -noout -checkip 127.0.0.1 >/dev/null

cp "$TMP_DIR/ca.pem" "$CA_TMP"
cp "$TMP_DIR/server.pem" "$SERVER_TMP"
chmod 0444 "$CA_TMP"
if [ "$SERVER_UID:$SERVER_GID" != "$(id -u):$(id -g)" ]; then
  chown "$SERVER_UID:$SERVER_GID" "$SERVER_TMP"
fi
chmod 0400 "$SERVER_TMP"

# Rename within each volume so readers never observe a partially written file.
mv -f "$CA_TMP" "$CA_CERT"
mv -f "$SERVER_TMP" "$SERVER_PEM"

log "Created the local CA at $CA_CERT."
log "Created the MongoDB server certificate bundle at $SERVER_PEM."
log "The CA private key was not persisted. These certificates are for local development only."
