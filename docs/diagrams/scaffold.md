# ParcelVault v0.0.5

## Repository architecture

```mermaid
flowchart TD
    Main[cmd/parcelvault] --> Config[internal/config]
    Main --> DB[internal/database]
    DB --> SQL[Embedded migrations for SQLite and PostgreSQL]
    Main --> API[internal/api]
    Main --> Auth[internal/auth]
    Main --> Server[internal/server]
    API --> Version[internal/version]
    API --> Auth
    API --> Parcels[internal/parcels]
    Main --> Scheduler[internal/scheduler]
    API -->|queues refreshes| Scheduler
    Scheduler --> DB
    Scheduler --> Demo[Opt-in demo courier]
    Parcels --> DB
    Auth --> DB
    Contract[api/openapi.yaml] -. describes .-> API
    Server -->|serves injected handler| API
    Main --> Logger[JSON slog on stderr]
    Server --> Logger
```

## Startup and shutdown

```mermaid
flowchart TD
    Start[Install SIGINT and SIGTERM handlers] --> Config[Merge defaults, JSON file and environment]
    Config --> Validate{Configuration valid?}
    Validate -->|No| Fail[Log sanitized error and exit 1]
    Validate -->|Yes| Storage{Database connected and migrated?}
    Storage -->|No| Fail
    Storage -->|Yes| Bind{Listener opened?}
    Bind -->|No| Fail
    Bind -->|Yes| Worker[Start refresh worker if demo courier is enabled]
    Worker --> Serve[Serve HTTP and report ready]
    Serve --> Signal[Receive SIGINT or SIGTERM]
    Signal --> Cancel[Cancel refresh worker context]
    Signal --> Drain[Mark unready, close listener and drain active requests]
    Drain --> Done{Finished before deadline?}
    Done -->|Yes| Complete[Log HTTP shutdown completion]
    Done -->|No| Force[Cancel request contexts and close connections]
    Complete --> Wait[Wait for worker exit and close database]
    Force --> Wait
    Cancel --> Wait
    Wait --> Exit[Exit with the HTTP shutdown result]
```

## High-level deployment

```mermaid
flowchart LR
    Remote[Optional remote client] -->|HTTPS| Proxy[Operator-managed reverse proxy on host]
    Proxy --> Port
    Local[Local client] --> Port[Host loopback port 8080]
    subgraph Docker[Docker Compose]
        Port --> App[ParcelVault on container port 8080]
        Probe[Container health check] -->|GET /readyz| App
        App -->|SQLite WAL| Volume[(parcelvault-data)]
        App -->|stderr| Logs[Size-limited Docker logs]
    end
```

The proxy is optional infrastructure supplied by the operator. The application runs as UID and GID 65532 with a read-only root filesystem.

## Storage schema

```mermaid
erDiagram
    USERS ||--o{ SESSIONS : owns
    USERS ||--o{ PARCELS : owns
    PARCELS ||--o| REFRESH_JOBS : queues
    USERS {
        uuid id PK
        text username UK
        text password_hash
        timestamp created_at
    }
    SESSIONS {
        uuid id PK
        uuid user_id FK
        bytes token_hash UK
        bigint last_used_at
        bigint expires_at
        bigint revoked_at
    }
    AUTH_BOOTSTRAP {
        int id PK
    }
    PARCELS {
        uuid id PK
        uuid owner_id FK
        text courier
        text tracking_number
        text status
        bigint created_at
        bigint updated_at
        bigint last_refreshed_at
    }
    REFRESH_JOBS {
        uuid parcel_id PK,FK
        bigint due_at
        int failures
        uuid lease_token
        bigint lease_until
    }
    COURIER_USAGE {
        text courier PK
        bigint window_start
        int consumed
    }
```

SQLite stores IDs and the user creation timestamp as text. PostgreSQL uses UUID and TIMESTAMPTZ. Session, parcel and scheduler timestamps are UTC Unix microseconds. Parcels are unique per account, courier and tracking number. Goose tracks schema versions in its own table.

## Authentication flow

```mermaid
sequenceDiagram
    participant O as Operator
    participant CLI as Bootstrap CLI
    participant D as Database
    participant C as Client
    participant A as Auth API
    O->>CLI: Enter username and password locally
    CLI->>D: Atomically claim bootstrap and create account
    C->>A: POST login with username and password
    A->>A: Check username rate limit and wait for a password slot
    A->>D: Read password hash and store session token digest
    A-->>C: Opaque bearer token
    C->>A: POST logout with bearer token
    A->>D: Revoke matching active session by token digest
    A-->>C: 204 No Content
```

## Parcel refresh flow

```mermaid
sequenceDiagram
    participant C as Client
    participant A as Parcel API
    participant D as Database
    participant W as Refresh worker
    participant P as Demo courier
    C->>A: POST refresh with bearer token and empty body
    A->>D: Validate session and resolve account
    alt Active session and empty request body
        A->>D: Check ownership and queue one job if the courier is enabled
        alt Owned parcel and enabled courier
            A-->>C: 202 Accepted
        else Parcel missing or outside account
            A-->>C: 404 Not Found
        else Courier unavailable
            A-->>C: 422 Unprocessable Content
        end
    else Invalid session or request body present
        A-->>C: 401 for invalid session or 413 for request body
    end
    W->>D: Lease due job and reserve quota
    alt Quota available
        W->>P: Fetch simulated status
        alt Refresh succeeds
            W->>D: Update cached status and remove job under active lease
        else Provider fails
            W->>D: Schedule a retry under active lease and preserve cached status
        end
    else Quota depleted
        W->>D: Move job to next quota window
    end
    C->>A: GET parcel with bearer token
    A->>D: Read the cached parcel scoped to the authenticated account
    A-->>C: Status and last successful refresh
```

## Parcel request flow

```mermaid
sequenceDiagram
    participant C as Client
    participant API as Parcel API
    participant A as Auth service
    participant DB as Database
    C->>API: Parcel request with bearer token
    API->>A: Hash the bearer token
    A->>DB: Find active session by digest and check both expiry limits
    alt Active session
        opt Last activity is at least one minute old
            A->>DB: Record session activity
        end
        A-->>API: Account UUID
        API->>DB: Read or change parcel using account UUID
        DB-->>API: Owner-scoped result
        API-->>C: Parcel response
    else Invalid or revoked session
        API-->>C: 401 Unauthorized
    end
```
