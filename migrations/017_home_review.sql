CREATE TABLE public.location_home_review_pending (
    location_id TEXT PRIMARY KEY
);

ALTER TABLE public.location_zone_blacklist
    ADD COLUMN home_review_started_at TIMESTAMPTZ
        CHECK (home_review_started_at IS NULL OR isfinite(home_review_started_at));
CREATE UNIQUE INDEX location_home_review_single_rule
    ON public.location_zone_blacklist ((true)) WHERE home_review_started_at IS NOT NULL;

CREATE TABLE public.location_home_review_episodes (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    rule_id BIGINT REFERENCES public.location_zone_blacklist(id) ON DELETE SET NULL,
    anchor_at TIMESTAMPTZ NOT NULL,
    started_at TIMESTAMPTZ NOT NULL CHECK (started_at > anchor_at),
    observed_through TIMESTAMPTZ NOT NULL CHECK (observed_through >= started_at),
    home_latitude DOUBLE PRECISION NOT NULL,
    home_longitude DOUBLE PRECISION NOT NULL,
    home_radius_m DOUBLE PRECISION NOT NULL,
    decision TEXT NOT NULL DEFAULT 'pending' CHECK (decision IN ('pending', 'home', 'away')),
    exit_at TIMESTAMPTZ,
    decided_through TIMESTAMPTZ,
    revision BIGINT NOT NULL DEFAULT 1,
    delivery_lease UUID,
    delivery_available_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    notified_at TIMESTAMPTZ,
    CHECK ((decision = 'away') = (exit_at IS NOT NULL)),
    CHECK ((decision <> 'pending') = (decided_through IS NOT NULL)),
    CHECK (decided_through BETWEEN started_at AND observed_through),
    CHECK (exit_at IS NULL OR exit_at BETWEEN anchor_at AND observed_through)
);
CREATE INDEX location_home_review_decided_rule_time
    ON public.location_home_review_episodes(rule_id, decided_through)
    WHERE decision <> 'pending';
CREATE INDEX location_home_review_rule_time
    ON public.location_home_review_episodes(rule_id, observed_through);
CREATE INDEX location_home_review_notifications
    ON public.location_home_review_episodes(delivery_available_at, id)
    WHERE notified_at IS NULL AND revision = 1;

CREATE TABLE public.location_home_review_state (
    rule_id BIGINT PRIMARY KEY REFERENCES public.location_zone_blacklist(id) ON DELETE CASCADE,
    last_observed_at TIMESTAMPTZ NOT NULL,
    inside_since TIMESTAMPTZ,
    anchor_at TIMESTAMPTZ,
    episode_id BIGINT REFERENCES public.location_home_review_episodes(id) ON DELETE SET NULL
);

CREATE TABLE public.location_home_review_answers (
    episode_id BIGINT NOT NULL REFERENCES public.location_home_review_episodes(id),
    revision BIGINT NOT NULL,
    decision TEXT NOT NULL,
    exit_at TIMESTAMPTZ,
    decided_through TIMESTAMPTZ,
    answered_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (episode_id, revision)
);

-- Home review observes the original fixes independently of whether route
-- rendering will hide them. The original geofence queue remains independent.
CREATE OR REPLACE FUNCTION public.geo_enqueue() RETURNS TRIGGER LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.source = 'ios' THEN
        INSERT INTO public.geo_pending(location_id) VALUES (NEW.id) ON CONFLICT DO NOTHING;
        IF NEW.accuracy > 0 AND NEW.accuracy <= 250
           AND NEW.quality_reason IN ('', 'speed', 'corroborated_jump', 'extreme_jump', 'uncertain_jump')
           AND EXISTS (
               SELECT FROM public.location_zone_blacklist r
               WHERE r.enabled AND r.mode = 'outside'
                 AND NEW.recorded_at >= greatest(r.starts_at, r.home_review_started_at)
                 AND r.home_review_started_at IS NOT NULL
           )
        THEN
            INSERT INTO public.location_home_review_pending(location_id) VALUES (NEW.id) ON CONFLICT DO NOTHING;
        END IF;
    END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION public.location_zone_blacklist_matches(point_lat DOUBLE PRECISION,
    point_lon DOUBLE PRECISION, measured_at TIMESTAMPTZ)
RETURNS BOOLEAN LANGUAGE sql STABLE STRICT AS $function$
    SELECT EXISTS (
        SELECT FROM public.location_zone_blacklist r
        WHERE r.enabled AND isfinite(measured_at) AND measured_at >= r.starts_at
          AND public.location_zone_blacklist_hits(r, point_lat, point_lon)
          AND NOT EXISTS (
              SELECT FROM public.location_zone_blacklist_exceptions e
              WHERE e.rule_id = r.id AND measured_at >= e.starts_at AND measured_at < e.ends_at
          )
          AND (
              r.mode <> 'outside' OR r.home_review_started_at IS NULL OR measured_at < r.home_review_started_at OR EXISTS (
                  SELECT FROM public.location_home_review_episodes e
                  WHERE e.rule_id = r.id
                    AND measured_at > e.anchor_at AND measured_at <= e.decided_through
                    AND e.decision <> 'pending'
                    AND (e.decision = 'home' OR measured_at < e.exit_at)
              )
          )
    );
$function$;

CREATE FUNCTION public.location_home_review_config_changed()
RETURNS trigger LANGUAGE plpgsql AS $function$
BEGIN
    IF OLD.home_review_started_at IS NOT NULL OR NEW.home_review_started_at IS NOT NULL THEN
        DELETE FROM public.location_home_review_state WHERE rule_id = NEW.id;
        IF OLD.home_review_started_at IS DISTINCT FROM NEW.home_review_started_at THEN
            PERFORM public.location_zone_blacklist_refresh(
                NEW, least(OLD.home_review_started_at, NEW.home_review_started_at), 'infinity'
            );
        END IF;
    END IF;
    RETURN NULL;
END;
$function$;

CREATE TRIGGER location_home_review_config_changed
AFTER UPDATE ON public.location_zone_blacklist FOR EACH ROW
WHEN ((OLD.home_review_started_at, OLD.enabled, OLD.mode, OLD.latitude, OLD.longitude, OLD.radius_m, OLD.starts_at)
    IS DISTINCT FROM
    (NEW.home_review_started_at, NEW.enabled, NEW.mode, NEW.latitude, NEW.longitude, NEW.radius_m, NEW.starts_at))
EXECUTE FUNCTION public.location_home_review_config_changed();
