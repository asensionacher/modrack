#!/bin/sh
set -eu
umask 077

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
directory="$root/.local/tls"

if [ -d "$directory" ] && [ -n "$(ls -A "$directory")" ]; then
  echo "TLS directory is not empty: $directory"
  echo "Existing certificates and keys were not changed."
  exit 1
fi
mkdir -p "$directory"
chmod 700 "$directory"

openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:3072 -out "$directory/root-ca.key" 2>/dev/null
openssl req -x509 -new -sha256 -days 3650 -key "$directory/root-ca.key" \
  -subj "/CN=TF Platform Development CA" \
  -addext "basicConstraints=critical,CA:TRUE,pathlen:0" \
  -addext "keyUsage=critical,keyCertSign,cRLSign" \
  -out "$directory/root-ca.crt"
openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 -out "$directory/server.key" 2>/dev/null
openssl req -new -sha256 -key "$directory/server.key" \
  -subj "/CN=registry.lan" -out "$directory/server.csr"
cat >"$directory/server.ext" <<'EOF'
basicConstraints=critical,CA:FALSE
keyUsage=critical,digitalSignature,keyEncipherment
extendedKeyUsage=serverAuth
subjectAltName=DNS:registry.lan,DNS:tf.registry.lan
EOF
openssl x509 -req -sha256 -days 365 -in "$directory/server.csr" \
  -CA "$directory/root-ca.crt" -CAkey "$directory/root-ca.key" -CAcreateserial \
  -extfile "$directory/server.ext" -out "$directory/server.crt" 2>/dev/null
rm -f "$directory/server.csr" "$directory/server.ext" "$directory/root-ca.srl"
chmod 600 "$directory/root-ca.key" "$directory/server.key"
chmod 644 "$directory/root-ca.crt" "$directory/server.crt"

echo "Development certificates created in $directory."
echo "Trust root-ca.crt on each client; keep both private keys secret."
