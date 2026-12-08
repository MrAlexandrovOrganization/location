WITH candidate AS (
    SELECT e.id FROM public.location_home_review_episodes e
    WHERE e.notified_at IS NULL AND e.revision = 1 AND e.delivery_available_at <= now()
      AND EXISTS (
          SELECT FROM public.location_zone_blacklist r
          WHERE r.id = e.rule_id AND r.enabled AND r.mode = 'outside' AND r.home_review_started_at IS NOT NULL
      )
    ORDER BY e.delivery_available_at, e.id
    LIMIT 1 FOR UPDATE SKIP LOCKED
)
UPDATE public.location_home_review_episodes e
SET delivery_lease = $1::uuid, delivery_available_at = now() + interval '1 minute'
FROM candidate c WHERE c.id = e.id
RETURNING e.id, e.rule_id, e.anchor_at, e.started_at, e.observed_through, e.decision,
          e.exit_at, e.home_latitude, e.home_longitude, e.home_radius_m, e.revision, e.decided_through
