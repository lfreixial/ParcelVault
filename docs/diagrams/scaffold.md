# ParcelVault v0.0.4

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
    Parcels --> DB
    Auth --> DB
    Auth --> Seed[(Ed25519 seed file)]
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
    Storage -->|Yes| Key{Signing key loaded?}
    Key -->|No| Fail
    Key -->|Yes| Bind{Listener opened?}
    Bind -->|No| Fail
    Bind -->|Yes| Serve[Serve HTTP and report ready]
    Serve --> Signal[Receive SIGINT or SIGTERM]
    Signal --> Drain[Mark unready, close listener and drain active requests]
    Drain --> Done{Finished before deadline?}
    Done -->|Yes| Exit[Log completion and exit 0]
    Done -->|No| Force[Cancel request contexts and close connections]
    Force --> Fail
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
        App -->|SQLite WAL and signing seed| Volume[(parcelvault-data)]
        App -->|stderr| Logs[Size-limited Docker logs]
    end
```

The proxy is optional infrastructure supplied by the operator. The application runs as UID and GID 65532 with a read-only root filesystem.

## Storage schema

```mermaid
erDiagram
    USERS ||--o{ SESSIONS : owns
    USERS ||--o{ PARCELS : owns
    SESSIONS ||--o{ REFRESH_TOKENS : issues
    USERS {
        uuid id PK
        text username UK
        text password_hash
        timestamp created_at
    }
    SESSIONS {
        uuid id PK
        uuid user_id FK
        bigint expires_at
        bigint revoked_at
    }
    REFRESH_TOKENS {
        text token_hash PK
        uuid session_id FK
        bigint used_at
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
        text create_key
        text create_fingerprint
    }
```

SQLite stores IDs and the user creation timestamp as text. PostgreSQL uses UUID and TIMESTAMPTZ. Session and refresh token timestamps are UTC Unix seconds. Parcel timestamps are UTC Unix microseconds. Goose tracks schema versions in its own table.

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
    A->>D: Read password hash and create session
    A-->>C: Access JWT and refresh token
    C->>A: POST refresh with current token
    A->>D: Lock session and inspect token digest
    alt Token is active
        A->>D: Consume token and store successor digest
        A-->>C: Replacement token pair
    else Token has been spent
        A->>D: Revoke session
        A-->>C: 401 Unauthorized
    end
    C->>A: POST logout with bearer JWT
    A->>D: Revoke matching active session
    A-->>C: 204 No Content
```

## Parcel request flow

```mermaid
sequenceDiagram
    participant C as Client
    participant API as Parcel API
    participant A as Auth service
    participant DB as Database
    C->>API: Parcel request with bearer JWT
    API->>A: Verify the access token
    A->>DB: Check user and active session
    alt Active session
        A-->>API: Account UUID
        API->>DB: Read or change parcel using account UUID
        DB-->>API: Owner-scoped result
        API-->>C: Parcel response
    else Invalid or revoked session
        API-->>C: 401 Unauthorized
    end
```
