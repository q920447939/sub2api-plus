-- One dispatch domain per database, like plus_dispatch_config. The snapshot is
-- the aggregate root. Generated columns make the unique invariant independent
-- of application checks. Dismissal keeps the episode reserved until cleared.
CREATE SEQUENCE IF NOT EXISTS plus_dispatch_incident_seq;
CREATE TABLE IF NOT EXISTS plus_dispatch_incident (
    id bigint PRIMARY KEY DEFAULT nextval('plus_dispatch_incident_seq'),
    snapshot jsonb NOT NULL,
    type_code text GENERATED ALWAYS AS (snapshot->>'type_code') STORED NOT NULL,
    scope_type text GENERATED ALWAYS AS (snapshot->>'scope_type') STORED NOT NULL,
    scope_key text GENERATED ALWAYS AS (snapshot->>'scope_key') STORED NOT NULL,
    status text GENERATED ALWAYS AS (snapshot->>'status') STORED NOT NULL,
    priority text GENERATED ALWAYS AS (snapshot->>'priority') STORED NOT NULL,
    version bigint GENERATED ALWAYS AS ((snapshot->>'version')::bigint) STORED NOT NULL,
    CHECK (status IN ('open','acknowledged','snoozed','verifying','resolved','dismissed')),
    CHECK (priority IN ('P0','P1','P2','P3')),
    CHECK ((snapshot->>'id')::bigint = id)
);
CREATE UNIQUE INDEX IF NOT EXISTS plus_dispatch_incident_active
    ON plus_dispatch_incident(type_code,scope_type,scope_key)
    WHERE NOT (snapshot ? 'cleared_at');
CREATE INDEX IF NOT EXISTS plus_dispatch_incident_history
    ON plus_dispatch_incident(type_code,scope_type,scope_key,id DESC);
CREATE TABLE IF NOT EXISTS plus_dispatch_incident_entity (
    incident_id bigint NOT NULL REFERENCES plus_dispatch_incident(id),
    account_id bigint NOT NULL,
    joined_at timestamptz NOT NULL,
    released_at timestamptz,
    PRIMARY KEY(incident_id,account_id,joined_at)
);
CREATE UNIQUE INDEX IF NOT EXISTS plus_dispatch_incident_member
    ON plus_dispatch_incident_entity(account_id,incident_id) WHERE released_at IS NULL;
CREATE INDEX IF NOT EXISTS plus_dispatch_incident_account_history
    ON plus_dispatch_incident_entity(account_id,incident_id,joined_at);
CREATE TABLE IF NOT EXISTS plus_dispatch_incident_event (
    id bigserial PRIMARY KEY,
    incident_id bigint NOT NULL REFERENCES plus_dispatch_incident(id),
    version bigint NOT NULL,
    at timestamptz NOT NULL,
    action text NOT NULL,
    actor_id bigint,
    account_id bigint,
    before_state jsonb,
    after_state jsonb NOT NULL,
    UNIQUE(incident_id,version)
);
CREATE INDEX IF NOT EXISTS plus_dispatch_incident_events
    ON plus_dispatch_incident_event(incident_id,id DESC);
CREATE TABLE IF NOT EXISTS plus_dispatch_incident_clock (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    evaluated_at timestamptz
);
INSERT INTO plus_dispatch_incident_clock(singleton) VALUES(true) ON CONFLICT DO NOTHING;
-- Preserve explicit isValid=false for the next read; no change to gate logic.
ALTER TABLE plus_dispatch_billing ADD COLUMN IF NOT EXISTS key_invalid boolean NOT NULL DEFAULT false;
