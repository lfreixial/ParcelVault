# ParcelVault

ParcelVault is a self-hosted parcel and shopping order service. Version 0.0.5 adds a persistent background refresh queue and an optional demo courier. SQLite works out of the box. Operators can also connect an existing PostgreSQL database.

## Run locally

With mise, Docker Engine, Compose and Buildx installed, run these commands from the repository root.

```sh
mise trust
mise run start
```

The start task builds the Go service inside Docker and streams its logs in the foreground. Press Ctrl-C to stop the container gracefully. While it runs, check the endpoints from another terminal.

```sh
curl -fsS http://127.0.0.1:8080/healthz
curl -fsS http://127.0.0.1:8080/readyz
curl -fsS http://127.0.0.1:8080/api/v1/version
```

| Path | Successful GET response | Meaning |
| --- | --- | --- |
| `/healthz` | `{"status":"ok"}` | The process can answer an HTTP request. |
| `/readyz` | `{"status":"ready"}` | The server is accepting work and its database responds within one second. A failed probe or shutdown returns 503 and `{"status":"unavailable"}`. |
| `/api/v1/version` | `{"version":"0.0.5"}` | Application release version. |

Each route also accepts HEAD. The API contract describes the response types and errors. [OpenAPI](api/openapi.yaml)

For standalone development, use `mise install` to install Go, `mise run check` to run the checks, and `mise run build` to produce `./bin/parcelvault`.

## Create the first account

From the same working directory and with the same database settings you use for the server, run this command after building the binary.

```sh
./bin/parcelvault bootstrap local-user
```

For the default Compose deployment, run these commands before starting the service.

```sh
docker compose build parcelvault
docker compose run --rm parcelvault bootstrap local-user
docker compose up parcelvault
```

Choose a username of 3–32 characters. Use lowercase ASCII letters, digits, underscores and hyphens, starting with a letter or digit. Choose a password of at least 15 characters and at most 1024 UTF-8 bytes, entered on a single line. The terminal prompt shows the minimum length and hides input for both entries. With redirected stdin, the command reads the password from the first line. Bootstrap is available once per database and refuses databases that already contain a user. It prints plain error messages to stderr and exits with status 1 on failure, 2 on incorrect usage and 130 when interrupted with Ctrl-C, which restores terminal echo. Run `parcelvault --help` for usage.

## Authenticate an API client

| Endpoint | Request | Success |
| --- | --- | --- |
| `POST /api/v1/auth/login` | JSON with `username` and `password`. | `200` with a single opaque bearer token. |
| `POST /api/v1/auth/logout` | `Authorization: Bearer <access_token>` and an empty body. | `204` and immediate session revocation. |

A session expires 30 days after login or after seven days of inactivity, whichever comes first. Login returns `access_token`, `token_type` and `expires_in`. The latter reports the absolute lifetime in seconds. Sign in again after a session expires. Login allows five attempts per username per server process, replenishes one attempt every six seconds and lets two password checks run concurrently. Use HTTPS for remote access. [OpenAPI](api/openapi.yaml)

Use Bash and `jq` to sign in locally without putting passwords or tokens in command arguments. Run this after bootstrapping `local-user` and starting the service.

```bash
read -rsp 'Password: ' password
printf '\n'
tokens=$(printf '%s' "$password" | jq -Rs '{username:"local-user",password:.}' |
  curl -fsS -H 'Content-Type: application/json' --data-binary @- http://127.0.0.1:8080/api/v1/auth/login)
unset password
```

## Manage parcels

Send the signed-in session's access token as a bearer token with each request.

| Endpoint | Behaviour |
| --- | --- |
| `POST /api/v1/parcels` | Create a parcel from `courier` and `tracking_number`. The response includes its ID and a `Location` header. |
| `GET /api/v1/parcels` | List your parcels newest first. The default page has up to 20 results. Use `limit` up to 100 and pass `next_cursor` as `cursor` to continue. |
| `GET /api/v1/parcels/{id}` | Read one parcel. |
| `PATCH /api/v1/parcels/{id}` | Update the courier, the tracking number or both. |
| `DELETE /api/v1/parcels/{id}` | Delete one parcel. |
| `POST /api/v1/parcels/{id}/refresh` | Queue a background refresh. The response is `202 Accepted` if the job is new or already pending. |

Use a lowercase courier code such as `royal_mail` and a tracking number of up to 128 ASCII letters, digits or hyphens, starting with a letter or digit. Both values are entered manually. Parcel status starts at `unknown`. A successful refresh records `last_refreshed_at`. Changing the courier or tracking number resets the cached status and cancels pending refreshes for the previous details. A courier and tracking number can appear only once per account. A duplicate create or edit returns `409 Conflict`. [OpenAPI](api/openapi.yaml)

After login, run this in the terminal that holds the `tokens` variable to create and list a sample parcel. Choose a different tracking number to create another sample.

```sh
printf 'Authorization: Bearer %s\n' "$(printf '%s' "$tokens" | jq -r '.access_token')" |
  curl -fsS -H @- -H 'Content-Type: application/json' \
    --data '{"courier":"royal_mail","tracking_number":"SAMPLE123"}' http://127.0.0.1:8080/api/v1/parcels
printf 'Authorization: Bearer %s\n' "$(printf '%s' "$tokens" | jq -r '.access_token')" |
  curl -fsS -H @- http://127.0.0.1:8080/api/v1/parcels
```

When you finish testing, revoke the session and clear the token variable.

```sh
printf 'Authorization: Bearer %s\n' "$(printf '%s' "$tokens" | jq -r '.access_token')" |
  curl -fsS -X POST -H @- http://127.0.0.1:8080/api/v1/auth/logout
unset tokens
```

## Try background refresh

After bootstrapping an account, start the service with the demo courier enabled.

```sh
PARCELVAULT_ENABLE_FAKE_COURIER=true ./bin/parcelvault
```

Sign in and run the following commands from the terminal holding the `tokens` variable. If `DEMO123` is already in your list, use its ID or choose a new tracking number.

```sh
parcel_id=$(printf 'Authorization: Bearer %s\n' "$(printf '%s' "$tokens" | jq -r '.access_token')" |
  curl -fsS -H @- -H 'Content-Type: application/json' \
    --data '{"courier":"fake","tracking_number":"DEMO123"}' http://127.0.0.1:8080/api/v1/parcels |
  jq -er '.id')
printf 'Authorization: Bearer %s\n' "$(printf '%s' "$tokens" | jq -r '.access_token')" |
  curl -fsS -X POST -H @- -o /dev/null -w 'HTTP %{http_code}\n' \
    "http://127.0.0.1:8080/api/v1/parcels/$parcel_id/refresh"
```

Read the parcel after the worker runs. The demo courier stores `in_transit` and a successful refresh timestamp.

```sh
printf 'Authorization: Bearer %s\n' "$(printf '%s' "$tokens" | jq -r '.access_token')" |
  curl -fsS -H @- "http://127.0.0.1:8080/api/v1/parcels/$parcel_id" | jq .
```

Send an empty request body. The server uses the account associated with the bearer token. A missing or revoked session returns `401`, a parcel outside the account returns `404`, and a request with a body returns `413`. Refresh requests for an unavailable courier return `422`.

The worker polls the queue once per second, retries failures with backoff and allows up to ten attempts per UTC minute for the demo courier. Phase 3 ships with simulated tracking data. Real courier support follows in Phase 4.

## Configuration

The standalone process reads built-in defaults, then the JSON file named by `PARCELVAULT_CONFIG_FILE`, then per-setting environment overrides. A file is optional. Use a single JSON object up to 64 KiB with string values and the exact keys below. Unknown file keys, unreadable files and invalid effective values cause startup to exit with status 1 before binding a port.

| File key | Environment variable | Standalone default | Accepted values |
| --- | --- | --- | --- |
| `listen_addr` | `PARCELVAULT_LISTEN_ADDR` | `127.0.0.1:8080` | IPv4 or bracketed IPv6 literal with port 1–65535, e.g. `[::1]:8080`. |
| `log_level` | `PARCELVAULT_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` (case-insensitive). |
| `shutdown_timeout` | `PARCELVAULT_SHUTDOWN_TIMEOUT` | `10s` | Positive Go duration up to `30s`. |
| `database_driver` | `PARCELVAULT_DATABASE_DRIVER` | `sqlite` | `sqlite` or `postgres`. |
| `sqlite_path` | `PARCELVAULT_SQLITE_PATH` | `data/parcelvault.db` | Local file path. Relative paths resolve from the working directory. |
| `postgres_dsn` | `PARCELVAULT_POSTGRES_DSN` | Empty | Required when using PostgreSQL. Supply the connection string through a protected file or the process environment. |
| `enable_fake_courier` | `PARCELVAULT_ENABLE_FAKE_COURIER` | `false` | `true` or `false` (lowercase). Set to `true` to enable the demo courier and its refresh worker. |

```sh
cp config.example.json config.json
mise run build
PARCELVAULT_CONFIG_FILE=./config.json PARCELVAULT_LOG_LEVEL=debug ./bin/parcelvault
```

The image sets `PARCELVAULT_LISTEN_ADDR=0.0.0.0:8080` inside the container. Compose probes that port and gives the process 35 seconds to stop. To use a custom file in Compose, mount it read-only and set `PARCELVAULT_CONFIG_FILE` to its container path. Lifecycle logs go to stderr as JSON.

## Storage and upgrades

Before binding HTTP, the service connects to its database and applies pending embedded migrations with a 30-second startup deadline. Upgrading from 0.0.4 preserves accounts, sessions and parcels while adding the refresh queue and quota state. Upgrading from 0.0.2 also adds opaque sessions and parcels.

The formats of migrations 00002 and 00003 changed before release. For local testing with an earlier unreleased build's database, point this build to a fresh database and bootstrap an account there. Keep the earlier database if you need its data.

Standalone SQLite creates its parent directory and database file if needed. Run one service instance per SQLite file on a writable local filesystem. Compose mounts the named volume `parcelvault-data` at `/var/lib/parcelvault`. Recreating the container or running `docker compose down` preserves the volume. `docker compose down -v` deletes it.

For PostgreSQL, create a database and give the service role permission to create tables in its schema. Set `PARCELVAULT_DATABASE_DRIVER=postgres` and provide `PARCELVAULT_POSTGRES_DSN` to the service. Use a verified TLS connection for remote deployments. To exercise both drivers locally, set `PARCELVAULT_TEST_POSTGRES_DSN` to a disposable PostgreSQL database with schema creation privileges and run `mise run check`. The migration tests create and remove a unique test schema.

## Repository

| Location | Responsibility |
| --- | --- |
| `cmd/parcelvault/` | Read configuration, install signal handlers, bind the listener and wire dependencies. |
| `internal/config/`, `internal/server/` | Validate settings and manage the HTTP lifecycle. |
| `internal/api/`, `internal/version/` | Serve the public contract and identify the application release. |
| `internal/auth/` | Bootstrap the local account, verify passwords, issue tokens and manage sessions. |
| `internal/parcels/` | Store, list and update parcel records scoped to their owner. |
| `internal/scheduler/` | Queue parcel refreshes, lease work and enforce the demo courier quota. |
| `api/`, `docs/` | OpenAPI, architecture decisions and diagrams. |
| `internal/database/`, `migrations/` | Database connections and embedded SQLite and PostgreSQL schema migrations. |
| `queries/`, remaining domain folders, `web/`, `clients/`, `integrations/` | Reserved locations for later milestones. |

See the [architecture and lifecycle diagrams](docs/diagrams/scaffold.md), [routing decision](docs/adr/0001-http-and-configuration.md), [local authentication decision](docs/adr/0003-local-authentication.md), [security policy](SECURITY.md), [contribution guide](CONTRIBUTING.md) and [changelog](CHANGELOG.md).
