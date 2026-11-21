#!/usr/bin/env bash
# Creates the private CA and the NATS server certificate in deploy/certs/
# (gitignored). Idempotent: existing files are kept unless --force.
#
#   scripts/gen-certs.sh                       # SANs: nats, localhost, 127.0.0.1
#   ORGCS_TLS_SANS="IP:192.168.0.15,DNS:gcs.lab" scripts/gen-certs.sh --force
#
# Robots verify the server with deploy/certs/ca.pem (copied by enroll-robot.sh).
# ca-key.pem never leaves this machine: anyone holding it can impersonate NATS.
# The server certificate is valid 2 years; re-run with --force before expiry
# (the CA, valid 10 years, is kept, so robots need no update).
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
DIR="$ROOT/deploy/certs"
FORCE=0
[[ "${1:-}" == "--force" ]] && FORCE=1
command -v openssl >/dev/null || { echo "gen-certs: openssl is required" >&2; exit 1; }
mkdir -p "$DIR"
chmod 700 "$DIR"
umask 077

if [[ ! -f "$DIR/ca.pem" ]]; then
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes \
    -keyout "$DIR/ca-key.pem" -out "$DIR/ca.pem" -days 3650 \
    -subj "/O=ANSL Ground Control/CN=ORGCS private CA" \
    -addext "basicConstraints=critical,CA:TRUE,pathlen:0" \
    -addext "keyUsage=critical,keyCertSign,cRLSign" 2>/dev/null
  echo "==> created CA deploy/certs/ca.pem"
fi

if [[ ! -f "$DIR/nats.pem" || $FORCE -eq 1 ]]; then
  SANS="DNS:nats,DNS:localhost,IP:127.0.0.1${ORGCS_TLS_SANS:+,$ORGCS_TLS_SANS}"
  openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes \
    -keyout "$DIR/nats-key.pem" -out "$DIR/nats.csr" -subj "/O=ANSL Ground Control/CN=nats" 2>/dev/null
  openssl x509 -req -in "$DIR/nats.csr" -CA "$DIR/ca.pem" -CAkey "$DIR/ca-key.pem" -CAcreateserial \
    -out "$DIR/nats.pem" -days 730 \
    -extfile <(printf 'subjectAltName=%s\nextendedKeyUsage=serverAuth\nkeyUsage=critical,digitalSignature\n' "$SANS") 2>/dev/null
  rm -f "$DIR/nats.csr" "$DIR/ca.srl"
  echo "==> created NATS certificate (SAN: $SANS)"
fi
# The NATS container runs as an unprivileged user and must read its key;
# the CA key stays owner-only.
chmod 644 "$DIR/ca.pem" "$DIR/nats.pem" "$DIR/nats-key.pem"
chmod 600 "$DIR/ca-key.pem"
chmod 755 "$DIR"
