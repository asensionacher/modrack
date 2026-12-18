#!/bin/sh
set -eu

host=${1:-tf.registry.lan}
root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
mkdir -p "$root/bin"
(cd "$root" && go build -o "$root/bin/git-credential-tfplatform" ./cmd/git-credential-tfplatform)

helper="$root/bin/git-credential-tfplatform"
if ! "$helper" --host="$host" erase </dev/null; then
  echo "Invalid registry host." >&2
  exit 1
fi

escaped=$(printf '%s' "$helper" | sed "s/'/'\\\\''/g")
entry="!'$escaped' --host='$host'"
key="credential.https://$host.helper"
if git config --global --get-all "$key" >/dev/null; then
  existing=$(git config --global --get-all "$key")
  if [ "$existing" = "$(printf '\n%s' "$entry")" ] || [ "$existing" = "$entry" ]; then
    echo "Git credential helper is already installed for $host."
    exit 0
  fi
  echo "A Git credential helper is already configured for $host. No Git configuration was changed." >&2
  exit 1
fi
git config --global --add "$key" ""
git config --global --add "$key" "$entry"
echo "Git credential helper installed for $host."
