INSERT INTO public.location_home_review_episodes(rule_id, anchor_at, started_at, observed_through,
    home_latitude, home_longitude, home_radius_m)
SELECT id, $2, $3, $3, latitude, longitude, radius_m FROM public.location_zone_blacklist
WHERE id = $1
  AND NOT EXISTS (
    SELECT FROM public.location_home_review_episodes
    WHERE rule_id = $1 AND observed_through > $2
  )
RETURNING id
