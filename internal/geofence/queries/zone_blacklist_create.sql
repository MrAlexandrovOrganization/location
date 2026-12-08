INSERT INTO public.location_zone_blacklist (request_id, name, latitude, longitude, radius_m, mode, enabled)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (request_id) DO UPDATE SET request_id = EXCLUDED.request_id
WHERE (location_zone_blacklist.name, location_zone_blacklist.latitude, location_zone_blacklist.longitude,
       location_zone_blacklist.radius_m, location_zone_blacklist.mode, location_zone_blacklist.enabled)
       IS NOT DISTINCT FROM
      (EXCLUDED.name, EXCLUDED.latitude, EXCLUDED.longitude, EXCLUDED.radius_m, EXCLUDED.mode, EXCLUDED.enabled)
RETURNING id, name, latitude, longitude, radius_m, mode, enabled, starts_at;
