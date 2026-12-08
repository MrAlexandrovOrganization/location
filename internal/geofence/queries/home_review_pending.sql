SELECT l.id, l.latitude, l.longitude, l.accuracy, l.recorded_at, l.quality_reason = ''
FROM public.location_home_review_pending q JOIN public.locations l ON l.id = q.location_id
WHERE l.recorded_at BETWEEN $1 AND $2
ORDER BY l.recorded_at, l.id
LIMIT 100
