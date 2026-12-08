CREATE TABLE public.location_zone_blacklist (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name TEXT NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 80),
    latitude DOUBLE PRECISION NOT NULL CHECK (latitude BETWEEN -90 AND 90),
    longitude DOUBLE PRECISION NOT NULL CHECK (longitude BETWEEN -180 AND 180),
    radius_m DOUBLE PRECISION NOT NULL CHECK (radius_m > 0 AND radius_m <= 100000),
    mode TEXT NOT NULL CHECK (mode IN ('inside', 'outside')),
    starts_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp() CHECK (isfinite(starts_at)),
    enabled BOOLEAN NOT NULL DEFAULT true
);

CREATE TABLE public.location_zone_blacklist_exceptions (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    rule_id BIGINT NOT NULL REFERENCES public.location_zone_blacklist(id) ON DELETE CASCADE,
    starts_at TIMESTAMPTZ NOT NULL CHECK (isfinite(starts_at)),
    ends_at TIMESTAMPTZ NOT NULL CHECK (isfinite(ends_at) AND ends_at > starts_at),
    note TEXT NOT NULL DEFAULT ''
);
CREATE INDEX location_zone_blacklist_exceptions_rule_time_idx
    ON public.location_zone_blacklist_exceptions(rule_id, starts_at);

-- Only zone matches need to store a second flag. Keep the existing effective
-- hidden flag for API and SQL readers, including the route and geofence queries.
ALTER TABLE public.locations ADD COLUMN zone_base_hidden BOOLEAN;
COMMENT ON COLUMN public.locations.zone_base_hidden IS
    'NULL without a zone match; otherwise the visibility flag before applying zone rules.';

CREATE FUNCTION public.location_zone_blacklist_hits(rule public.location_zone_blacklist,
    point_lat DOUBLE PRECISION, point_lon DOUBLE PRECISION)
RETURNS BOOLEAN LANGUAGE sql IMMUTABLE STRICT AS $function$
    SELECT CASE WHEN point_lat BETWEEN -90 AND 90 AND point_lon BETWEEN -180 AND 180
        THEN (public.location_distance_m(rule.latitude, rule.longitude, point_lat, point_lon)
              <= rule.radius_m) = (rule.mode = 'inside')
        ELSE false
    END;
$function$;

CREATE FUNCTION public.location_zone_blacklist_matches(point_lat DOUBLE PRECISION,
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
    );
$function$;

-- PostgreSQL runs same-kind triggers in name order. An explicit SET hidden
-- supplies a new base value, even if a zone already made hidden true.
CREATE FUNCTION public.location_blacklist_set_base_hidden()
RETURNS trigger LANGUAGE plpgsql AS $function$
BEGIN
    NEW.zone_base_hidden := NULL;
    RETURN NEW;
END;
$function$;

CREATE TRIGGER location_blacklist_base_hidden
BEFORE UPDATE OF hidden ON public.locations
FOR EACH ROW EXECUTE FUNCTION public.location_blacklist_set_base_hidden();

CREATE OR REPLACE FUNCTION public.location_blacklist_hide_point()
RETURNS trigger LANGUAGE plpgsql VOLATILE AS $function$
DECLARE
    base_hidden BOOLEAN := coalesce(NEW.zone_base_hidden, NEW.hidden);
BEGIN
    IF NOT base_hidden AND public.location_blacklist_matches(NEW.latitude, NEW.longitude) THEN
        base_hidden := true;
    END IF;
    IF public.location_zone_blacklist_matches(NEW.latitude, NEW.longitude, NEW.recorded_at) THEN
        NEW.zone_base_hidden := base_hidden;
        NEW.hidden := true;
    ELSE
        NEW.zone_base_hidden := NULL;
        NEW.hidden := base_hidden;
    END IF;
    RETURN NEW;
END;
$function$;

DROP TRIGGER location_blacklist_point ON public.locations;
CREATE TRIGGER location_blacklist_point
BEFORE INSERT OR UPDATE OF latitude, longitude, hidden, recorded_at, zone_base_hidden ON public.locations
FOR EACH ROW EXECUTE FUNCTION public.location_blacklist_hide_point();

DROP TRIGGER location_blacklist_points_lock ON public.locations;
CREATE TRIGGER location_blacklist_points_lock
BEFORE INSERT OR UPDATE OF latitude, longitude, hidden, recorded_at, zone_base_hidden ON public.locations
FOR EACH STATEMENT EXECUTE FUNCTION public.location_blacklist_lock_points();

-- Legacy rules still hide matching points permanently. In particular, remember
-- their effect even when a reversible zone got there first.
CREATE OR REPLACE FUNCTION public.location_blacklist_apply_rules()
RETURNS trigger LANGUAGE plpgsql VOLATILE AS $function$
BEGIN
    IF NOT EXISTS (SELECT FROM changed_rules WHERE enabled) THEN
        RETURN NULL;
    END IF;

    UPDATE public.locations l SET hidden = true
    FROM changed_rules b
    WHERE b.enabled AND b.radius_m = 0 AND NOT coalesce(l.zone_base_hidden, l.hidden)
      AND l.latitude = b.latitude AND l.longitude = b.longitude;

    UPDATE public.locations l SET hidden = true
    FROM changed_rules b
    WHERE b.enabled AND b.radius_m > 0 AND NOT coalesce(l.zone_base_hidden, l.hidden)
      AND l.latitude BETWEEN b.latitude - b.radius_m / 100000
                         AND b.latitude + b.radius_m / 100000
      AND public.location_distance_m(b.latitude, b.longitude, l.latitude, l.longitude) <= b.radius_m;
    RETURN NULL;
END;
$function$;

-- Changing configuration uses the same transaction lock as legacy rules, so
-- a point is either included in this refresh or evaluated against the new rules.
CREATE TRIGGER location_zone_blacklist_lock
BEFORE INSERT OR UPDATE OR DELETE OR TRUNCATE ON public.location_zone_blacklist
FOR EACH STATEMENT EXECUTE FUNCTION public.location_blacklist_lock_rules();
CREATE TRIGGER location_zone_blacklist_exceptions_lock
BEFORE INSERT OR UPDATE OR DELETE OR TRUNCATE ON public.location_zone_blacklist_exceptions
FOR EACH STATEMENT EXECUTE FUNCTION public.location_blacklist_lock_rules();

CREATE FUNCTION public.location_zone_blacklist_refresh(rule public.location_zone_blacklist,
    from_time TIMESTAMPTZ, until_time TIMESTAMPTZ)
RETURNS void LANGUAGE sql VOLATILE AS $function$
    UPDATE public.locations l SET zone_base_hidden = l.zone_base_hidden
    WHERE rule.enabled AND l.recorded_at >= greatest(rule.starts_at, from_time)
      AND l.recorded_at < until_time
      AND public.location_zone_blacklist_hits(rule, l.latitude, l.longitude)
      AND (l.zone_base_hidden IS NOT NULL) <>
          public.location_zone_blacklist_matches(l.latitude, l.longitude, l.recorded_at);
$function$;

CREATE FUNCTION public.location_zone_blacklist_refresh_rule()
RETURNS trigger LANGUAGE plpgsql AS $function$
BEGIN
    IF TG_OP <> 'INSERT' THEN
        PERFORM public.location_zone_blacklist_refresh(OLD, OLD.starts_at, 'infinity');
    END IF;
    IF TG_OP <> 'DELETE' THEN
        PERFORM public.location_zone_blacklist_refresh(NEW, NEW.starts_at, 'infinity');
    END IF;
    RETURN NULL;
END;
$function$;

CREATE FUNCTION public.location_zone_blacklist_refresh_exception()
RETURNS trigger LANGUAGE plpgsql AS $function$
BEGIN
    IF TG_OP <> 'INSERT' THEN
        PERFORM public.location_zone_blacklist_refresh(r, OLD.starts_at, OLD.ends_at)
        FROM public.location_zone_blacklist r WHERE r.id = OLD.rule_id;
    END IF;
    IF TG_OP <> 'DELETE' THEN
        PERFORM public.location_zone_blacklist_refresh(r, NEW.starts_at, NEW.ends_at)
        FROM public.location_zone_blacklist r WHERE r.id = NEW.rule_id;
    END IF;
    RETURN NULL;
END;
$function$;

CREATE TRIGGER location_zone_blacklist_refresh_rule
AFTER INSERT OR UPDATE OF latitude, longitude, radius_m, mode, starts_at, enabled OR DELETE
ON public.location_zone_blacklist FOR EACH ROW EXECUTE FUNCTION public.location_zone_blacklist_refresh_rule();
CREATE TRIGGER location_zone_blacklist_refresh_exception
AFTER INSERT OR UPDATE OF rule_id, starts_at, ends_at OR DELETE
ON public.location_zone_blacklist_exceptions FOR EACH ROW EXECUTE FUNCTION public.location_zone_blacklist_refresh_exception();

-- TRUNCATE takes relation locks before any trigger runs. PostgreSQL can reject
-- concurrent TRUNCATE as a deadlock, with no partial changes to visibility.
CREATE FUNCTION public.location_zone_blacklist_refresh_all()
RETURNS trigger LANGUAGE plpgsql AS $function$
BEGIN
    UPDATE public.locations l SET zone_base_hidden = l.zone_base_hidden
    WHERE (l.zone_base_hidden IS NOT NULL) <>
          public.location_zone_blacklist_matches(l.latitude, l.longitude, l.recorded_at);
    RETURN NULL;
END;
$function$;

CREATE TRIGGER location_zone_blacklist_refresh_truncate
AFTER TRUNCATE ON public.location_zone_blacklist
FOR EACH STATEMENT EXECUTE FUNCTION public.location_zone_blacklist_refresh_all();
CREATE TRIGGER location_zone_blacklist_exceptions_refresh_truncate
AFTER TRUNCATE ON public.location_zone_blacklist_exceptions
FOR EACH STATEMENT EXECUTE FUNCTION public.location_zone_blacklist_refresh_all();
