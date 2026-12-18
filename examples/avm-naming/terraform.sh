#!/bin/sh
set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)

if [ "${TF_TOKEN_tf_registry_lan+x}" != x ]; then
  helper="$example_dir/../../bin/git-credential-tfplatform"
  if [ ! -x "$helper" ]; then
    echo "Install the Git credential helper as described in README.md." >&2
    exit 1
  fi
  credential=$(printf 'protocol=https\nhost=tf.registry.lan\n\n' | "$helper" --host=tf.registry.lan get)
  TF_TOKEN_tf_registry_lan=$(printf '%s\n' "$credential" | sed -n 's/^password=//p')
  unset credential
  if [ -z "$TF_TOKEN_tf_registry_lan" ]; then
    echo "No registry token found. Run terraform login tf.registry.lan first." >&2
    exit 1
  fi
  export TF_TOKEN_tf_registry_lan
fi

TF_CLI_CONFIG_FILE="$example_dir/terraform.rc"
export TF_CLI_CONFIG_FILE
cd "$example_dir"
exec terraform "$@"
