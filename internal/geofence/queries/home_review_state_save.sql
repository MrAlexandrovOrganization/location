INSERT INTO public.location_home_review_state(rule_id, last_observed_at, inside_since, anchor_at, episode_id)
VALUES($1, $2, $3, $4, $5)
ON CONFLICT (rule_id) DO UPDATE SET last_observed_at = excluded.last_observed_at,
    inside_since = excluded.inside_since, anchor_at = excluded.anchor_at,
    episode_id = excluded.episode_id
