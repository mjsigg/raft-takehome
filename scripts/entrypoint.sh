#!/bin/sh
# With BWS_ACCESS_TOKEN set, fetch app secrets from Bitwarden Secrets Manager and start the server with them.
# Without it (local Compose, zero-key mode), start the server directly.
set -eu

if [ -n "${BWS_ACCESS_TOKEN:-}" ]; then
  exec bws run -- ./raft-server
fi
exec ./raft-server
