-- Serialize the cutover with geofence processing and block concurrent inserts
-- until the trigger, pending queue, and baseline are changed together.
LOCK TABLE locations IN SHARE ROW EXCLUSIVE MODE;
SELECT pg_advisory_xact_lock(736402812);
CREATE OR REPLACE FUNCTION geo_enqueue() RETURNS TRIGGER LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.source = 'ios' THEN
        INSERT INTO geo_pending(location_id) VALUES (NEW.id) ON CONFLICT DO NOTHING;
    END IF;
    RETURN NEW;
END;
$$;
DELETE FROM geo_pending;
UPDATE geo_states SET state='unknown', candidate='', candidate_since=NULL,
    last_observed_at=NULL, last_location_id='';
