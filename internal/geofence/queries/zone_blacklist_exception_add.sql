INSERT INTO public.location_zone_blacklist_exceptions (request_id, rule_id, starts_at, ends_at)
VALUES ($1, $2, $3, $4)
ON CONFLICT (request_id) DO UPDATE SET request_id = EXCLUDED.request_id
WHERE (location_zone_blacklist_exceptions.rule_id, location_zone_blacklist_exceptions.starts_at,
       location_zone_blacklist_exceptions.ends_at)
       IS NOT DISTINCT FROM (EXCLUDED.rule_id, EXCLUDED.starts_at, EXCLUDED.ends_at);
