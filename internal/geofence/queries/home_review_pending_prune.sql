DELETE FROM public.location_home_review_pending q
WHERE NOT EXISTS (
    SELECT FROM public.locations l
    WHERE l.id = q.location_id AND l.recorded_at BETWEEN $1 AND $2
)
