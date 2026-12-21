-- Additive upgrade; 281's reservation protects both live and suppressed episodes.
CREATE INDEX IF NOT EXISTS plus_dispatch_incident_queue
 ON plus_dispatch_incident(priority,id DESC) WHERE status IN ('open','acknowledged','snoozed','verifying');
CREATE INDEX IF NOT EXISTS plus_dispatch_incident_closed
 ON plus_dispatch_incident(id DESC) WHERE status IN ('resolved','dismissed');
ALTER TABLE plus_dispatch_incident_clock ADD COLUMN IF NOT EXISTS lease_until timestamptz;
ALTER TABLE plus_dispatch_incident_entity ADD COLUMN IF NOT EXISTS release_reason text;
-- Account action receipts are append-only; NULL does not consume a lifecycle version.
ALTER TABLE plus_dispatch_incident_event ALTER COLUMN version DROP NOT NULL;
ALTER TABLE plus_dispatch_billing ADD COLUMN IF NOT EXISTS incident_fp text;
CREATE TABLE IF NOT EXISTS plus_dispatch_incident_success (
 account_id bigint PRIMARY KEY,
 fp text NOT NULL,
 started_at timestamptz NOT NULL
);
