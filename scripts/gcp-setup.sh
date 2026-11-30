#!/bin/sh
# One-time GCP setup for the Cloud Run deployment. Safe to rerun: each step skips what already exists.
#
#   scripts/gcp-setup.sh <project-id>
#
# Reads the bws access token from the macOS Keychain item `bws-access-token`, the same item
# `make up-ai` uses. The token is sent straight to Secret Manager and is never printed or written to disk.
set -eu

PROJECT="${1:?usage: scripts/gcp-setup.sh <project-id>}"
SECRET="bws-access-token"
SA_NAME="raft-run"
SA="${SA_NAME}@${PROJECT}.iam.gserviceaccount.com"

echo "==> APIs"
gcloud services enable \
  secretmanager.googleapis.com run.googleapis.com \
  cloudbuild.googleapis.com artifactregistry.googleapis.com \
  --project "$PROJECT"

echo "==> Service account $SA"
if ! gcloud iam service-accounts describe "$SA" --project "$PROJECT" >/dev/null 2>&1; then
  gcloud iam service-accounts create "$SA_NAME" --project "$PROJECT" \
    --display-name="Raft Cloud Run"
fi

echo "==> Secret $SECRET"
if ! gcloud secrets describe "$SECRET" --project "$PROJECT" >/dev/null 2>&1; then
  gcloud secrets create "$SECRET" --project "$PROJECT" --replication-policy=automatic
fi
if [ -z "$(gcloud secrets versions list "$SECRET" --project "$PROJECT" --limit=1 --format='value(name)')" ]; then
  security find-generic-password -a "$USER" -s "$SECRET" -w \
    | gcloud secrets versions add "$SECRET" --project "$PROJECT" --data-file=-
  echo "    added version from Keychain"
else
  echo "    version already present, not replaced"
fi

echo "==> Grant $SA read access to $SECRET only"
gcloud secrets add-iam-policy-binding "$SECRET" --project "$PROJECT" \
  --member="serviceAccount:$SA" --role=roles/secretmanager.secretAccessor >/dev/null

echo "Done. Next: connect the GitHub repo to Cloud Build and deploy (see README)."
