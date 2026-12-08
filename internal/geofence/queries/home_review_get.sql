SELECT id, rule_id, anchor_at, started_at, observed_through, decision, exit_at,
       home_latitude, home_longitude, home_radius_m, revision, decided_through
FROM public.location_home_review_episodes WHERE id = $1
