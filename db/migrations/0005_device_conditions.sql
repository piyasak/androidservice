-- Runtime conditions set on a running device (network, battery, location, rotation). They end when the
-- device stops or restarts, so the control plane clears them then. '{}' means none.
ALTER TABLE devices ADD COLUMN conditions jsonb NOT NULL DEFAULT '{}'::jsonb;
