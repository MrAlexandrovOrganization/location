-- Keep both ends of a long fragment and sample the rest in event-time order.
WITH path AS (
    SELECT latitude, longitude, recorded_at, row_number() OVER track AS n,
           count(*) OVER () AS total
    FROM public.locations
    WHERE source = 'ios' AND recorded_at BETWEEN $1 AND $2
      AND latitude BETWEEN -90 AND 90 AND longitude BETWEEN -180 AND 180
      AND quality_reason IN ('', 'speed', 'corroborated_jump', 'extreme_jump', 'uncertain_jump')
    WINDOW track AS (ORDER BY recorded_at, id)
)
SELECT latitude, longitude, recorded_at FROM path
WHERE total <= 64 OR n = 1 OR n = total OR n % ((total + 61) / 62) = 0
ORDER BY n
