DELETE FROM public.location_home_review_pending WHERE location_id = ANY($1::text[])
