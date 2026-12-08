-- Refresh the closed episode interval with the existing exclusive-upper-bound API.
SELECT public.location_zone_blacklist_refresh(r, $2::timestamptz, $3::timestamptz + interval '1 microsecond')
FROM public.location_zone_blacklist r
WHERE r.id = $1
