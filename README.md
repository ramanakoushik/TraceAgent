# TraceAgent

Observability for AI coding agents. TraceAgent records what tools such as Claude Code, Gemini CLI and OpenCode do during a coding session (prompts, responses, tool calls, terminal commands, file access and code changes), removes secrets, raises alerts on risky actions, and lets you replay any session step by step.

```
Developer's machine                     Docker host
AI tool ─hook / OTLP─▶ collector ─HTTPS─▶ backend (Go) ─▶ PostgreSQL
                                            │  REST + WebSocket
                              browser ◀─────┴── dashboard (Next.js)
```

## Run it

You need Docker with Compose 2.24 or newer.

```sh
cp .env.example .env          # then set DB_PASSWORD, e.g. openssl rand -hex 24
docker compose up -d --build
```

Open http://localhost:3000 and choose **Create an organization**. Save the token you are shown: it is your sign-in, and it is displayed only once.

To look around with sample data, run `docker compose exec backend traceagent-replay`. It creates a separate demo organization with ten sessions, prints a token for it, and reports latency, storage and alert accuracy.

## Put it on a server

1. Point a domain at the server and open ports 80 and 443.
2. Set `DB_PASSWORD` and `DOMAIN` in `.env`.
3. Run:

   ```sh
   docker compose -f docker-compose.yml -f docker-compose.prod.yml up -d --build
   ```

This adds a Caddy container that obtains and renews the HTTPS certificate. After creating your organization, set `ALLOW_SIGNUP=false` and run the command again so nobody else can create one.

**Backups.** All state is in PostgreSQL: `docker compose exec db pg_dump -U traceagent traceagent > backup.sql`. Nothing is deleted automatically.

**More capacity.** The backend keeps no session state, so you can run several copies behind a load balancer against one database. Live updates reach every copy through PostgreSQL `LISTEN/NOTIFY`, which needs a direct connection, not a transaction-mode pooler. Rate limits on sign-in, sign-up and joining are counted per copy.

## Connect a developer

1. The employer shares the organization ID from the **Team** page.
2. The developer opens **Join your team**, accepts the consent notice and saves their token.
3. The **Account** page shows two commands, one to install the collector and one to connect it:

   ```sh
   curl -fsSL https://traceagent.example.com/install.sh | sh
   ~/.local/bin/traceagent-collector setup --server https://traceagent.example.com
   ```

`setup` adds hooks and telemetry variables to `~/.claude/settings.json` and, if Gemini CLI is present, telemetry settings to `~/.gemini/settings.json`. If OpenCode is present, it adds one plugin file, `~/.config/opencode/plugins/traceagent.js`. Other settings are kept, and the previous file is saved next to it as `settings.json.traceagent-backup`.

| Command | Effect |
| --- | --- |
| `traceagent-collector status` | connection, queue and recording state |
| `traceagent-collector pause` / `resume` | stop or continue recording |
| `traceagent-collector token` | enter a new token after replacing it |
| `traceagent-collector install-service` | start at login (needed for Gemini CLI) |
| `traceagent-collector uninstall` | remove hooks, settings and local data |

**OpenCode** loads plugins only after installing its own `@opencode-ai/plugin` package. With OpenCode 1.18.31 that first install can hang. `setup` prints the `npm install` command that avoids it when the package is missing.

If the server is unreachable, events wait on disk (already redacted, up to 10,000) and are sent in order when it returns.

## Lost tokens

An employer can issue a new token for anyone on the **Team** page. If the employer's own token is lost, whoever runs the server can replace it:

```sh
docker compose exec backend traceagent-server employers
docker compose exec backend traceagent-server reissue-token <employee id>
```

## TraceAgent's own health

http://localhost:9090 on the server shows latency, queue depth, database connections and dropped events. `/metrics` on the same port serves Prometheus. Set `OTEL_EXPORTER_OTLP_ENDPOINT` to export metrics and logs over OpenTelemetry.

## Develop

```sh
make test            # Go tests with a temporary PostgreSQL, then type check and Jest
cd frontend && npm run dev
```

| Path | Contents |
| --- | --- |
| `backend/cmd` | server, collector and sample replay programs |
| `backend/internal` | `redact`, `event` (classifier), `rules`, `ingest`, `store`, `hub`, `api`, `otlp`, `collector`, `telemetry` |
| `frontend` | dashboard |

All settings are listed in `.env.example`.
