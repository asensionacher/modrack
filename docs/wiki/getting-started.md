---
layout: guide
title: Getting started
nav: getting-started
permalink: /wiki/getting-started/
---

# Getting started

## Local quickstart

1. Copy `.env.example` to `.env`. Set a unique database password, registry token and administrator password. Generate random values with `openssl rand -hex 32`; the database password must be hexadecimal for the included Compose URL. Set the token inside the `REGISTRY_TOKENS` JSON array, not as the whole value. Keep `.env` private.

   `BOOTSTRAP_ADMIN_USERNAME` and `BOOTSTRAP_ADMIN_PASSWORD` create the initial local administrator only when no users exist. The password must be 12–72 bytes. Once created, changing these environment variables does **not** change the stored account or password. Global administrators can create additional accounts; password changes, account deletion, and recovery are not implemented yet.

2. If `.local/tls` does not already contain development certificates, generate a local CA and server certificate:

   ```sh
   ./scripts/generate-dev-certs.sh
   ```

   This creates `.local/tls/root-ca.crt`, `.local/tls/root-ca.key`, `server.crt`, and `server.key`. Private keys are ignored by Git and excluded from Docker builds. The script refuses to overwrite an existing nonempty TLS directory. Never commit or share the keys. These certificates are for local development, not production.

3. Make both hostnames resolve to your machine. For local development, add this line to `/etc/hosts` (or the equivalent hosts file on your operating system):

   ```text
   127.0.0.1 registry.lan tf.registry.lan
   ```

4. Trust `.local/tls/root-ca.crt` in your operating system and browser. For example, on Debian/Ubuntu:

   ```sh
   sudo install -m 0644 .local/tls/root-ca.crt /usr/local/share/ca-certificates/tfplatform-dev.crt
   sudo update-ca-certificates
   ```

   On Linux, Edge or other Chromium-based browsers may additionally use the current user's NSS database. If the system trust command succeeds but Edge still reports `ERR_CERT_AUTHORITY_INVALID`, import the same CA into the existing NSS database and restart Edge completely:

   ```sh
   certutil -d "sql:$HOME/.pki/nssdb" -A -t "C,," -n "TF Platform Development CA" -i "$PWD/.local/tls/root-ca.crt"
   ```

   The NSS database location can differ by browser installation. On Debian/Ubuntu, `certutil` is provided by `libnss3-tools`. Firefox or other browsers using a separate certificate store may also need the CA imported into that store. On other operating systems, use their certificate trust tools. Do not bypass certificate verification. Terraform must trust this CA as well; on Linux, when not installing the CA system-wide, a shell can use a combined trust bundle:

   ```sh
   cat /etc/ssl/certs/ca-certificates.crt .local/tls/root-ca.crt > .local/tls/terraform-ca-bundle.crt
   export SSL_CERT_FILE="$PWD/.local/tls/terraform-ca-bundle.crt"
   ```

5. Start the registry and proxy:

   ```sh
   docker compose up --build
   ```

6. Open `https://registry.lan` and sign in with the administrator username and password. Terraform and OpenTofu discover modules and private providers at `tf.registry.lan`. The database, Git mirrors, and provider artifacts and signing key are stored in separate Compose volumes. `REGISTRY_TOKENS` is still required by the server configuration; users can instead use interactive CLI login or [personal tokens for automation]({{ '/wiki/access/#personal-tokens-for-automation' | relative_url }}) without sharing a static token.

Existing installations must add the two bootstrap variables to their `.env` before starting this version for the first time.

The proxy listens on `127.0.0.1:443`; the backend and database have no published ports. Configure DNS, certificate distribution, network exposure and a hardened reverse proxy separately for a real deployment; do not expose this development setup as-is. The proxy uses `registry.lan` for the web/API and `tf.registry.lan` for Terraform discovery and module endpoints. Unknown TLS hostnames are rejected.

Compose sets the backend's `PUBLIC_ORIGIN` from `WEB_ORIGIN` (default `https://registry.lan`) and provides `MODULE_REGISTRY_HOST` (default `tf.registry.lan`) for the UI's Terraform snippets. A `PUBLIC_ORIGIN` entry in an existing `.env` is no longer used by Compose. If local port 443 is unavailable, set `HTTPS_HOST_PORT=8443`, `WEB_ORIGIN=https://registry.lan:8443`, and `MODULE_REGISTRY_HOST=tf.registry.lan:8443` in `.env`, then include `:8443` in browser and Terraform URLs. The names themselves are fixed in the proxy configuration and certificate; changing them requires updating both. For Vite development without Compose, start the Go service with `PUBLIC_ORIGIN=http://localhost:5173` and visit Vite at that origin.
