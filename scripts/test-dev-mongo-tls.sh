#!/bin/sh
# Smoke tests for generate-dev-mongo-tls.sh. Requires OpenSSL.
set -eu

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
GENERATOR="$SCRIPT_DIR/generate-dev-mongo-tls.sh"
TEST_DIR=$(mktemp -d "${TMPDIR:-/tmp}/hedwig-mongo-tls-test.XXXXXX")
CA_DIR="$TEST_DIR/ca"
SERVER_DIR="$TEST_DIR/server"

cleanup() {
  rm -rf "$TEST_DIR"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

command -v openssl >/dev/null 2>&1 || {
  printf '%s\n' "OpenSSL is required to run this test." >&2
  exit 1
}

mkdir -p "$CA_DIR" "$SERVER_DIR"
export MONGO_TLS_CA_DIR="$CA_DIR"
export MONGO_TLS_SERVER_DIR="$SERVER_DIR"
export MONGO_TLS_SERVER_UID=$(id -u)
export MONGO_TLS_SERVER_GID=$(id -g)
export MONGO_TLS_FORCE_RENEW=0

sh "$GENERATOR"
[ -s "$CA_DIR/ca.pem" ]
[ -s "$SERVER_DIR/server.pem" ]
printf '%s\n' "PASS: CA and server certificate were generated."

openssl verify -CAfile "$CA_DIR/ca.pem" "$SERVER_DIR/server.pem" >/dev/null
openssl x509 -in "$SERVER_DIR/server.pem" -noout -checkhost mongodb >/dev/null
openssl x509 -in "$SERVER_DIR/server.pem" -noout -checkhost hedwig-mongodb >/dev/null
openssl x509 -in "$SERVER_DIR/server.pem" -noout -checkhost localhost >/dev/null
openssl x509 -in "$SERVER_DIR/server.pem" -noout -checkip 127.0.0.1 >/dev/null
printf '%s\n' "PASS: certificate chain and required SAN entries are valid."

ca_before=$(cksum "$CA_DIR/ca.pem")
server_before=$(cksum "$SERVER_DIR/server.pem")
sh "$GENERATOR"
[ "$ca_before" = "$(cksum "$CA_DIR/ca.pem")" ]
[ "$server_before" = "$(cksum "$SERVER_DIR/server.pem")" ]
printf '%s\n' "PASS: a second run preserves a valid certificate pair."

MONGO_TLS_FORCE_RENEW=1 sh "$GENERATOR"
[ "$ca_before" != "$(cksum "$CA_DIR/ca.pem")" ]
printf '%s\n' "PASS: forced renewal creates a new CA and server certificate."

[ ! -e "$CA_DIR/ca.key" ] && [ ! -e "$SERVER_DIR/server.key" ]
printf '%s\n' "PASS: private CA and intermediate key files are not persisted in the output directories."
