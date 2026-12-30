# Forum

A web forum written in Go with SQLite. Members can post in one or more
categories, comment, and like or dislike posts and comments. Everyone can read.

The pages are plain HTML and CSS rendered on the server, with no JavaScript.

## Run it

With Docker:

```sh
docker compose up --build
```

Or with Go 1.27+ and a C compiler such as gcc, which `go-sqlite3` needs:

```sh
go run .
```

Then open <http://localhost:8080>.

| Variable  | Default    | Meaning                   |
|-----------|------------|---------------------------|
| `PORT`    | `8080`     | Port to listen on         |
| `DB_PATH` | `forum.db` | Where to keep the database |

In Docker the database lives in the `forum-data` volume, so it survives
rebuilding the container. `docker compose down -v` deletes it.

## Test it

```sh
go test ./...
```

## How it is organised

| Path                 | Contents                                         |
|----------------------|--------------------------------------------------|
| `main.go`            | Configuration, startup and shutdown              |
| `internal/database`  | Schema and every SQL query                       |
| `internal/server`    | Routes, sessions, validation and page rendering  |
| `web`                | HTML templates and CSS, embedded in the binary   |

## Database

```mermaid
erDiagram
    users ||--o| sessions : "has at most one"
    users ||--o{ posts : writes
    users ||--o{ comments : writes
    users ||--o{ post_reactions : gives
    users ||--o{ comment_reactions : gives
    posts ||--o{ comments : has
    posts ||--|{ post_categories : "is in"
    categories ||--o{ post_categories : groups
    posts ||--o{ post_reactions : receives
    comments ||--o{ comment_reactions : receives

    users {
        integer id PK
        text email UK
        text username UK
        text password_hash
        integer created_at
    }
    sessions {
        text id PK "UUID"
        integer user_id FK, UK
        integer expires_at
    }
    categories {
        integer id PK
        text slug UK
        text name
        text description
    }
    posts {
        integer id PK
        integer user_id FK
        text title
        text body
        integer created_at
    }
    post_categories {
        integer post_id PK, FK
        integer category_id PK, FK
    }
    comments {
        integer id PK
        integer post_id FK
        integer user_id FK
        text body
        integer created_at
    }
    post_reactions {
        integer post_id PK, FK
        integer user_id PK, FK
        integer value "1 like, -1 dislike"
    }
    comment_reactions {
        integer comment_id PK, FK
        integer user_id PK, FK
        integer value "1 like, -1 dislike"
    }
```

To change the categories, edit the list at the end of
`internal/database/schema.sql`. New ones are added at the next start.

## Behaviour worth knowing

- **One session per user.** Logging in ends the session in any other browser.
  Sessions last 24 hours.
- **Passwords** are stored as bcrypt hashes.
- **Reactions** toggle: pressing Like twice removes it, and pressing Dislike
  after Like replaces it.
- **Filters combine**, for example posts you liked in Music.
