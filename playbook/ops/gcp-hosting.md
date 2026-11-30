---
summary: State of the optional Cloud Run deployment, what exists in GCP, and what is left. Open before deploying or tearing down.
tags: [cloud-run, cloud-sql, deploy, secrets, demo]
---

# GCP hosting

Optional bonus in the [brief](../challenge/brief.md). Docker Compose stays the required local path.

## State (2026-11-29): set up, not deployed
- Project `raft-takehome`, region `us-central1`.
- APIs: Secret Manager, Cloud Run, Cloud Build, Artifact Registry, Cloud SQL Admin.
- Runtime service account `raft-run`: read access to the `bws-access-token` secret, plus project role `roles/cloudsql.client`.
- Cloud SQL `raft-db`: Postgres 16, `db-f1-micro`, zonal, 10 GB SSD, database and user `raft`. **Bills while it exists** (estimated about $10/month). It has a public IP; authorized networks have not been checked.
- bws holds `DATABASE_URL` (Cloud SQL socket form, cloud only), `TYPESAFE_API_KEY`, `ANTHROPIC_API_KEY`. Compose and `make run-ai` set their own local `DATABASE_URL` (read from the files, not retested).

## How
- `scripts/gcp-setup.sh <project-id>` covers the first four APIs, `raft-run`, and the token secret. It does **not** cover Cloud SQL or the `cloudsql.client` role.
- The image's `scripts/entrypoint.sh` runs `bws run` only when `BWS_ACCESS_TOKEN` is set.
- Deploy needs: `raft-run`, the token via `--set-secrets`, `--add-cloudsql-instances`, `APP_CONFIG_PATH=../config/app.yaml`, `APP_CONFIG_OVERLAY=../config/gcp.yaml`, `--max-instances=1`.
- Push-to-deploy needs a Cloud Build GitHub connection (browser authorization) and the work merged to `main`.

## Open
- `seed_on_startup` is `false` and the GCP overlay is `read_only`, so a new hosted database would likely show no deals and visitors could not add any. Decide how the demo gets data before deploying.
- Tested 2026-11-29: bws in the image loads all three secrets with the real token; Cloud SQL answers through `cloud-sql-proxy --gcloud-auth` with the bws credentials (no tables yet); no authorized networks are configured. Untested: the app on Cloud Run over the database socket, including first-start migrations.
- Build service account permissions are unverified (policy read hit a rate limit). Check them if the first source deploy fails.
- Before deploying, bring the latest app work into `gcp-hosting`.
- `--min-instances=1` during the demo period avoids cold starts, at extra cost.

## Footgun
- `TARGETARCH` is empty without BuildKit. The Dockerfile uses `apk --print-arch`.
