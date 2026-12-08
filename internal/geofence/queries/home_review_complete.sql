UPDATE public.location_home_review_episodes
SET notified_at = CASE WHEN $3::boolean THEN now() END, delivery_lease = NULL,
    delivery_available_at = now() + interval '1 minute'
WHERE id = $1 AND delivery_lease = $2::uuid AND notified_at IS NULL
