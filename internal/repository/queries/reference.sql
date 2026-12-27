-- Do not reset continuity at UTC/date bucket boundaries. Network fixes keep
-- their own predecessor; GPS prefers a fresh, reasonably precise network fix.
-- Visible quality warnings are historical data, not trusted anchors/support.
-- $3 selects the iOS stream, which can come from a different phone.
-- Each branch can stop at the newest qualifying fix via the time indexes.
-- Sorting the entire history by a CASE expression made each upload O(history).
WITH eligible AS NOT MATERIALIZED (
    SELECT * FROM public.locations
    WHERE NOT hidden AND quality_reason = ''
      AND recorded_at < $1 AND accuracy BETWEEN 0 AND 500
      AND (source = 'ios') = $3::boolean
), preferred AS MATERIALIZED (
    (SELECT * FROM eligible
     WHERE $2 = 'network' AND provider = 'network'
     ORDER BY recorded_at DESC, id DESC LIMIT 1)
    UNION ALL
    (SELECT * FROM eligible
     WHERE $2 = 'gps' AND provider = 'network' AND accuracy > 0 AND accuracy <= 250
       AND recorded_at >= $1::timestamptz - interval '2 minutes'
     ORDER BY recorded_at DESC, id DESC LIMIT 1)
), chosen AS MATERIALIZED (
    SELECT * FROM preferred
    UNION ALL
    (SELECT * FROM eligible WHERE NOT EXISTS (SELECT FROM preferred)
     ORDER BY recorded_at DESC, id DESC LIMIT 1)
)
SELECT c.id, c.latitude, c.longitude, c.accuracy, c.live_period, c.date, c.hidden,
       c.source::text, c.recorded_at, c.provider, c.quality_reason,
       c.raw_payload, c.raw_sha256, c.measurement_key, c.measurement_elapsed_ns,
       c.accuracy > 0 AND c.accuracy <= 250
       AND c.recorded_at >= $1::timestamptz - interval '4 minutes'
       AND support.samples >= 2
       AND support.first_at <= c.recorded_at - interval '30 seconds' AS corroborated,
       c.accuracy > 0 AND c.accuracy <= 250
       AND c.recorded_at >= $1::timestamptz - interval '4 minutes'
       AND support.samples >= 1
       AND support.first_at <= c.recorded_at - interval '30 seconds' AS corroborated_pair
FROM chosen c
CROSS JOIN LATERAL (
    SELECT count(*) AS samples, min(p.recorded_at) AS first_at
    FROM public.locations p
    WHERE NOT p.hidden AND p.quality_reason = '' AND p.provider = c.provider
      AND (p.source = 'ios') = $3::boolean
      AND p.accuracy > 0 AND p.accuracy <= 250
      AND p.recorded_at < c.recorded_at
      AND p.recorded_at >= c.recorded_at - interval '3 minutes'
      AND public.location_distance_m(p.latitude,p.longitude,c.latitude,c.longitude) <= 250
) support;
