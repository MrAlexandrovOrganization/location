UPDATE public.location_zone_blacklist
SET name = $2, latitude = $3, longitude = $4, radius_m = $5, mode = $6, enabled = $7
WHERE id = $1
RETURNING id, name, latitude, longitude, radius_m, mode, enabled, starts_at;
