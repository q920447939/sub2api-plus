-- The polling clock of plus_dispatch_account_fp is not a rotation clock.
-- Record the actual change separately; no tokens, hashes or account history.
ALTER TABLE plus_dispatch_billing ADD COLUMN IF NOT EXISTS incident_started_at timestamptz;

CREATE TABLE IF NOT EXISTS plus_dispatch_incident_epoch (
    account_id bigint PRIMARY KEY,
    changed_at timestamptz NOT NULL
);

CREATE OR REPLACE FUNCTION plus_dispatch_note_incident_epoch()
RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
    INSERT INTO plus_dispatch_incident_epoch(account_id, changed_at)
    VALUES (NEW.id, clock_timestamp())
    ON CONFLICT (account_id) DO UPDATE SET changed_at = EXCLUDED.changed_at;
    RETURN NEW;
END
$$;

DROP TRIGGER IF EXISTS plus_dispatch_incident_rotation ON accounts;
CREATE TRIGGER plus_dispatch_incident_rotation
AFTER UPDATE OF credentials, type, platform ON accounts
FOR EACH ROW WHEN (
    OLD.type IS DISTINCT FROM NEW.type OR OLD.platform IS DISTINCT FROM NEW.platform OR
    (OLD.credentials->>'base_url') IS DISTINCT FROM (NEW.credentials->>'base_url') OR
    (OLD.credentials->>'api_key') IS DISTINCT FROM (NEW.credentials->>'api_key') OR
    (OLD.credentials->>'access_token') IS DISTINCT FROM (NEW.credentials->>'access_token') OR
    (OLD.credentials->>'refresh_token') IS DISTINCT FROM (NEW.credentials->>'refresh_token')
)
EXECUTE FUNCTION plus_dispatch_note_incident_epoch();

-- Ignore proofs from earlier builds, which could include partial responses.
INSERT INTO plus_dispatch_incident_epoch(account_id,changed_at)
SELECT account_id,statement_timestamp() FROM plus_dispatch_incident_success
ON CONFLICT (account_id) DO NOTHING;
