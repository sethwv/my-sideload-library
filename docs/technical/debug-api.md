---
title: Debug API
parent: Technical
nav_order: 2
---

# Temporary debug API

The separate read-only debug API is disabled by default. It provides build,
uptime and integration state (`/status`), library and enrichment counts
(`/library`), and background task summaries (`/tasks`). The `/` endpoint lists
available diagnostics.

To enable it for a native deployment, set `DEBUG_ENABLED=true` and set
`DEBUG_ADDR` to the host's LAN address and port, for example
`192.168.1.10:8081`, then restart the server. The default address is
`127.0.0.1:8081`, which is reachable only locally.

For Docker Compose, add an override with the host's actual LAN IP:

```yaml
services:
  sideload-library:
    environment:
      DEBUG_ENABLED: "true"
      DEBUG_ADDR: "0.0.0.0:8081"
    ports:
      - "192.168.1.10:8081:8081"
```

The container must listen on its network interface rather than its loopback
interface for Docker's port mapping to work. Do not publish the host port on
all interfaces. Check the host firewall, router port forwarding, IPv6, and
reverse proxy configuration to ensure the port is not reachable from the
internet. The application does not enforce a same-subnet restriction.

Each enabled startup prints a new bearer token once to stdout. Retrieve it from
the server output or container logs, then use it with each request:

```bash
curl -H "Authorization: Bearer YOUR_TOKEN" http://192.168.1.10:8081/status
```

Use `/schema/index`, `/schema/users`, or `/schema/tasks` to discover the
available tables and columns. Run a single read-only SELECT with:

```bash
curl -X POST http://192.168.1.10:8081/query \
  -H "Authorization: Bearer YOUR_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"database":"index","sql":"SELECT id, title FROM books WHERE id > ?","params":[0]}'
```

The databases are `index`, `users`, and `tasks`. Queries run on a consistent
in-memory snapshot, and results are returned without an application-imposed
size limit. Large databases and result sets can consume substantial memory.
Use SQL `LIMIT` when inspecting large tables. Two schema or query requests may
run concurrently. SQLite functions are restricted to a small set of common
read-only functions.

Passwords, tokens, credential hashes, connection secrets, and error text are
excluded using the `sensitive_columns` metadata in each database. New ordinary
columns are visible by default. A migration that adds a sensitive column must
mark it in the same database migration. This depends on maintainers identifying
sensitive fields, and free-form data, URLs, and paths can still contain secrets. Debug access
can also reveal private user and library data. Other features can use the same
metadata, but raw backups still contain secrets unless explicitly sanitized.

For schema changes, insert `(table_name, column_name)` into
`sensitive_columns` in the same database migration as a sensitive field.
Use `*` as the column name to exclude a whole table. For example:

```sql
ALTER TABLE example ADD COLUMN access_secret TEXT;
INSERT INTO sensitive_columns (table_name, column_name)
VALUES ('example', 'access_secret');
```

The task database currently creates its schema in Go rather than using SQL
migrations, so update its metadata in `src/internal/tasks/tasks.go`.

This is plain HTTP. Anyone able to observe the network traffic can see the
token and responses, and anyone with access to retained process or container
logs can retrieve the token. Use it only on a trusted network. Disable debug
mode and restart the server when finished; restarting also rotates the token.
