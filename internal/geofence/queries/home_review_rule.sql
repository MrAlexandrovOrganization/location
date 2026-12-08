SELECT r.id, r.latitude, r.longitude, r.radius_m, greatest(r.starts_at, r.home_review_started_at),
       s.last_observed_at, s.inside_since, s.anchor_at, s.episode_id, e.started_at
FROM public.location_zone_blacklist r
LEFT JOIN public.location_home_review_state s ON s.rule_id = r.id
LEFT JOIN public.location_home_review_episodes e ON e.id = s.episode_id
WHERE r.home_review_started_at IS NOT NULL AND r.enabled AND r.mode = 'outside'
