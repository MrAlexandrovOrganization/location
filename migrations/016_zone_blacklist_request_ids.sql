-- DBeaver rules and exceptions predate API requests and keep their original IDs.
ALTER TABLE public.location_zone_blacklist ADD COLUMN request_id UUID UNIQUE;
ALTER TABLE public.location_zone_blacklist_exceptions ADD COLUMN request_id UUID UNIQUE;
