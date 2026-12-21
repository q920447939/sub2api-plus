-- Keep 283 checksums and the accounts trigger intact. Credential-only writers
-- must not need direct access to incident state. Resolve the installed function
-- once at migration time, including for deployments outside the public schema.
DO $migration$
DECLARE
    app_schema name;
    fn_body text;
BEGIN
    SELECT n.nspname INTO STRICT app_schema
    FROM pg_catalog.pg_trigger t
    JOIN pg_catalog.pg_proc p ON p.oid = t.tgfoid
    JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace
    WHERE t.tgrelid = 'accounts'::pg_catalog.regclass
      AND t.tgname = 'plus_dispatch_incident_rotation'
      AND p.proname = 'plus_dispatch_note_incident_epoch';

    -- Qualify the write target and restrict this function to its original
    -- source. Do not resolve application objects via the caller's search_path.
    fn_body := pg_catalog.format($body$
        BEGIN
            IF TG_TABLE_SCHEMA <> %1$L OR TG_TABLE_NAME <> 'accounts' OR TG_OP <> 'UPDATE' THEN
                RAISE EXCEPTION 'unexpected incident rotation source';
            END IF;
            INSERT INTO %1$I.plus_dispatch_incident_epoch(account_id, changed_at)
            VALUES (NEW.id, pg_catalog.clock_timestamp())
            ON CONFLICT (account_id) DO UPDATE SET changed_at = EXCLUDED.changed_at;
            RETURN NEW;
        END
    $body$, app_schema);

    EXECUTE pg_catalog.format(
        'CREATE OR REPLACE FUNCTION %I.plus_dispatch_note_incident_epoch()
         RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER
         SET search_path = pg_catalog, pg_temp AS %L', app_schema, fn_body);
    EXECUTE pg_catalog.format(
        'REVOKE EXECUTE ON FUNCTION %I.plus_dispatch_note_incident_epoch() FROM PUBLIC', app_schema);
END
$migration$;
