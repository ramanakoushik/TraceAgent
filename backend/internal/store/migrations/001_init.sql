-- Core tables follow section 6.1 (step 6) of the project report. Columns the
-- report's features need but its schema excerpt omits are marked "added".
CREATE EXTENSION IF NOT EXISTS pg_trgm;

CREATE TABLE organizations (
    org_id          UUID PRIMARY KEY,
    name            TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    next_session_no BIGINT NOT NULL DEFAULT 1,            -- added: "#601" style numbers
    redaction       JSONB NOT NULL DEFAULT '{}',          -- added: configurable redaction
    alert_rules     JSONB NOT NULL DEFAULT '[]'           -- added: configurable rules
);

CREATE TABLE employees (
    emp_id           UUID PRIMARY KEY,
    org_id           UUID NOT NULL REFERENCES organizations(org_id) ON DELETE CASCADE,
    name             TEXT NOT NULL,
    role             TEXT NOT NULL CHECK (role IN ('employer','employee')),
    token_hash       TEXT UNIQUE NOT NULL,
    consent          BOOLEAN NOT NULL DEFAULT false,
    status           TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','disabled')), -- ER diagram
    token_expires_at TIMESTAMPTZ NOT NULL,                -- added: token lifetime
    consent_at       TIMESTAMPTZ,                         -- added: evidence of consent
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX ON employees (org_id);

CREATE TABLE sessions (
    session_id    UUID PRIMARY KEY,
    emp_id        UUID NOT NULL REFERENCES employees(emp_id) ON DELETE CASCADE,
    tool          TEXT NOT NULL,
    started_at    TIMESTAMPTZ NOT NULL,
    duration_s    INT NOT NULL DEFAULT 0,
    risk          TEXT NOT NULL DEFAULT 'safe' CHECK (risk IN ('safe','warning','critical')),
    org_id        UUID NOT NULL REFERENCES organizations(org_id) ON DELETE CASCADE, -- added from here
    number        BIGINT NOT NULL,
    title         TEXT NOT NULL DEFAULT '',
    project       TEXT NOT NULL DEFAULT '',
    model         TEXT NOT NULL DEFAULT '',
    ended_at      TIMESTAMPTZ,
    last_event_at TIMESTAMPTZ NOT NULL,
    event_count   INT NOT NULL DEFAULT 0,
    next_seq      INT NOT NULL DEFAULT 1,
    UNIQUE (org_id, number)
);
CREATE INDEX ON sessions (org_id, started_at DESC);
CREATE INDEX ON sessions (emp_id, started_at DESC);
CREATE INDEX ON sessions (last_event_at) WHERE ended_at IS NULL;

CREATE TABLE events (
    event_id    UUID PRIMARY KEY,
    session_id  UUID NOT NULL REFERENCES sessions(session_id) ON DELETE CASCADE,
    type        TEXT NOT NULL CHECK (type IN ('prompt','response','tool','terminal','file','code')),
    payload     JSONB NOT NULL,
    risk_flag   BOOLEAN NOT NULL DEFAULT false,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),       -- when the backend received it
    action      TEXT NOT NULL,                            -- added from here
    seq         INT NOT NULL,
    occurred_at TIMESTAMPTZ NOT NULL,                     -- when the agent acted
    tool_use_id TEXT,
    -- the payload's text values without its field names, for substring search
    search      TEXT GENERATED ALWAYS AS (jsonb_path_query_array(payload, 'strict $.** ? (@.type() == "string")')::text) STORED
);
CREATE INDEX ON events (session_id, created_at);
CREATE INDEX ON events (session_id, occurred_at, seq);
CREATE UNIQUE INDEX events_tool_use ON events (session_id, tool_use_id) WHERE tool_use_id IS NOT NULL;
CREATE INDEX ON events USING GIN (search gin_trgm_ops);

CREATE TABLE alerts (
    alert_id    UUID PRIMARY KEY,
    event_id    UUID NOT NULL UNIQUE REFERENCES events(event_id) ON DELETE CASCADE, -- at most one per event
    session_id  UUID NOT NULL REFERENCES sessions(session_id) ON DELETE CASCADE,
    org_id      UUID NOT NULL REFERENCES organizations(org_id) ON DELETE CASCADE,
    rule        TEXT NOT NULL,
    severity    TEXT NOT NULL CHECK (severity IN ('critical','high','medium','low')),
    status      TEXT NOT NULL DEFAULT 'new' CHECK (status IN ('new','investigating','acknowledged','resolved')),
    title       TEXT NOT NULL,
    description TEXT NOT NULL,
    source      TEXT NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by  UUID REFERENCES employees(emp_id) ON DELETE SET NULL
);
CREATE INDEX ON alerts (org_id, created_at DESC);
CREATE INDEX ON alerts (session_id, rule, created_at);

-- added: the "Starred sessions" card in Fig 8.1; stars are personal
CREATE TABLE session_stars (
    emp_id     UUID NOT NULL REFERENCES employees(emp_id) ON DELETE CASCADE,
    session_id UUID NOT NULL REFERENCES sessions(session_id) ON DELETE CASCADE,
    PRIMARY KEY (emp_id, session_id)
);
