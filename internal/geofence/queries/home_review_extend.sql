UPDATE public.location_home_review_episodes
SET observed_through = $2
WHERE id = $1 AND observed_through < $2
