WITH updated AS (
    UPDATE public.location_home_review_episodes
    SET decision = $2, exit_at = $3, revision = revision + 1,
        decided_through = CASE WHEN $2 = 'pending' THEN NULL ELSE observed_through END
    WHERE id = $1 AND revision = $4
    RETURNING id, revision, decision, exit_at, decided_through
)
INSERT INTO public.location_home_review_answers(episode_id, revision, decision, exit_at, decided_through)
SELECT id, revision, decision, exit_at, decided_through FROM updated
RETURNING revision, decided_through
