SELECT id, rule_id, anchor_at, started_at, observed_through, decision, exit_at,
       home_latitude, home_longitude, home_radius_m, revision, decided_through
FROM public.location_home_review_episodes
WHERE ($1::bigint = 0 OR id < $1)
ORDER BY id DESC
LIMIT $2
