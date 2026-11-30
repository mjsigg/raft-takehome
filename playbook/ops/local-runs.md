---
summary: How to start, rebuild, test, inspect, and stop the app locally with Docker. Open before running or rebuilding anything.
tags: [docker, compose, make, ports, testing]
---

# Local Runs

Docker Compose is the path RAFT asked for. Hosting is separate: [gcp-hosting.md](gcp-hosting.md).

## Start and stop

| Goal | Command |
| :--- | :--- |
| What reviewers run, no keys | `docker compose up --build` (http://localhost:8080) |
| Same, in the background | `make up` |
| With Bitwarden keys | `make up-ai` |
| Stop and keep data | `make down` |
| Logs | `make logs` |

- Ports: `APP_PORT` and `POSTGRES_PORT`. `make` defaults to 8080 and 5433; plain Compose to 8080 and 5432.
- `make` sets `APP_USERNAME` from the computer account (recorded on overrides). Plain Compose uses `local-reviewer`.
- Without keys the page check is keyword-based and no offers are extracted.
- Migrations run at startup. The container uses its own Postgres; a bws token is not passed in, so local runs never touch Cloud SQL.

## Side-by-side stacks
Give each stack its own project and ports so data stays separate:

    make up-ai COMPOSE_PROJECT_NAME=raft-test APP_PORT=8091 POSTGRES_PORT=5546

| Project | Ports (app, Postgres) | State on 2026-11-30 |
| :--- | :--- | :--- |
| `raft-test` | 8091, 5546 | Michael's test app, current code |
| `raft-verify` | 8090, 5545 | older code and data |
| `raft-takehome` | 5433 (Postgres only) | main dev database, schema 9 |
| `raft-takehome-gcp` | 8095, 5443 | belongs to the other worktree |

- Pause or resume: `docker compose -p <project> stop` / `start`.
- `docker compose -p <project> down -v` **deletes that stack's data**. Use it only on a stack you created for a check, or when Michael asks.

## Before rebuilding a stack someone is using
1. Check that nothing is running. This prints the pages still being checked:

       curl -s localhost:8091/api/source-documents | python3 -c "import json,sys; print([d['publisher'] for d in json.load(sys.stdin)['documents'] if d['run_state']=='running'])"

2. Rebuild with the same project and ports.
3. Check `/api/health`. With keys, `grader_provider` is `jev` and `planner_provider` is `claude`.

A rebuild or a tab reload interrupts checks, including child pages.

## Test

| What | Command |
| :--- | :--- |
| Vet, race tests, typecheck | `make test` |
| Grade extraction (paid calls) | `make answer-key RUNS=1` |
| Accept an intended pipeline change | `cd backend && UPDATE_PIPELINE_TRACE=1 go test ./ingest -run TestPipelineTrace`, then review the diff |

Database tests skip unless given a disposable database:

    docker run --rm -d --name raft-dbtest -e POSTGRES_USER=t -e POSTGRES_PASSWORD=t -e POSTGRES_DB=t -p 127.0.0.1:5547:5432 postgres:16-alpine
    cd backend && RAFT_SOURCE_TEST_DATABASE_URL='postgres://t:t@127.0.0.1:5547/t?sslmode=disable' go test ./...
    docker stop raft-dbtest

## Run a source
Find & Add Deals -> preset -> **Run pipeline**. An unchanged page reuses its saved result, except after an override, an unread section, an unjudged offer, or when nothing passed. Presets worth knowing: example.com (blocked; page override), VA Year-Round (all offers held), Dinova (good offers held; offer override).

## If something goes wrong
- **Port 8080 in use:** an old `map-poc` process holds it. Use `APP_PORT=8081`, or ask Michael before stopping it.
- **"Missing access token":** use a `-ai` make target; it reads the Keychain item.
- **Card says interrupted:** the tab, server, or rebuild stopped it. Run the page again.
- **Offer cannot be promoted, "cites no page blocks":** saved before blocks. Check the page again.
