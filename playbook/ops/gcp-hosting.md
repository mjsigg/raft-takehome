---
summary: State of the optional Cloud Run deployment, what exists in GCP, and what is left. Open before deploying or tearing down.
tags: [cloud-run, cloud-sql, deploy, secrets, demo]
---

# GCP hosting

Optional bonus in the [brief](../challenge/brief.md). Docker Compose stays the required local path.

## Hosted demo (2026-12-01)

- A temporary Cloud Run service in `password` mode (`config/gcp.yaml`), with one instance max, concurrency 200, 1 GiB, a 600s timeout, and the source check limit at 5. Data is in Cloud SQL. Migrations and starter data loaded into an empty database on first start. The link and password are shared separately.
- It was deployed from a copy of the working tree holding only the app files.
- Verified: 401 without or with a wrong login, 403 cross-site; headless Chrome ran location search, shop scan, a trip, and a source check, with the login sent only to the app's origin. The browser sign-in prompt was not tried by a person.
- Take down: delete the Cloud Run service. That does **not** stop Cloud SQL charges; stop or delete the instance separately. Then remove the login secret.

## Redeploy

Do this after pushing a change the hosted demo should have. A local-only change (for example Compose ports) does not need it.

1. Clone the pushed commit into a new, empty folder. This leaves out `.env`, logs, and local notes.
2. `gcloud run deploy <service> --source <clone> --region us-central1 --project <project>`. Settings, secrets, the Cloud SQL attachment, and who may invoke it carry over. Migrations run at startup.
3. Check: 401 without and with a wrong login; with the login, `/api/health` shows the expected providers; a cross-site POST returns 403; the security headers are present; a trip with a start returns a report with weather years, history, and no failed steps.
4. Check the revision's logs for migrations, `listening`, errors, and warnings.
5. Browser check: add the login in Playwright `route()` for the app's origin only.

Saved data stays in Cloud SQL across redeploys. Offers testers added survived the 2026-12-01 redeploy. Starter data loads only into an empty database, so changing the seed file does not change the hosted data.

Last redeploy: 2026-12-01, commit `51fe535`, migration 18 applied; the checks above passed.

## Footguns
- **bws token secret ends in a newline** (`gcp-setup.sh` pipes `security -w`), and the container exited with `Error decoding base64`. `entrypoint.sh` now strips it. The stored secret and setup script are unchanged.
- **Never test a login with Playwright `extraHTTPHeaders`:** it sends the header to every host, including map tile servers. Add it in `route()` for the app's origin only.
- Headless Chrome with Playwright `httpCredentials` hung on the Cloud Run URL (worked locally; curl's challenge flow worked). Cause unknown.
- `TARGETARCH` is empty without BuildKit. The Dockerfile uses `apk --print-arch`.

## Setup

The [GCP setup script](../../scripts/gcp-setup.sh) enables the needed APIs and creates the service account and its access to one secret. Cloud SQL is provisioned separately.

## Still open for a public deployment
- `/api/geocode` calls public Nominatim without shared throttling. Add an application-wide limit before wider use. [Nominatim usage policy](https://operations.osmfoundation.org/policies/nominatim/)
- The shared login has no lockout and cannot tell users apart.
