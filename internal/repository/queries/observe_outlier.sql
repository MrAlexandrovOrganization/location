INSERT INTO public.location_outlier_observations(location_id, reference_id)
SELECT id, $2 FROM public.locations
WHERE id = $1 AND zone_base_hidden IS NULL;
