#!/bin/sh
# With BWS_ACCESS_TOKEN set, fetch app secrets from Bitwarden Secrets Manager and start the server with them.
# Without it (local Compose, zero-key mode), start the server directly.
set -eu

if [ -n "${BWS_ACCESS_TOKEN:-}" ]; then
  # A secret saved from a command's output can end in a newline, which bws rejects.
  BWS_ACCESS_TOKEN="$(printf '%s' "$BWS_ACCESS_TOKEN" | tr -d '\r\n')"
  export BWS_ACCESS_TOKEN
  exec bws run -- ./raft-server
fi
exec ./raft-server
