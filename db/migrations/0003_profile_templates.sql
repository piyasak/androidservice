-- Profiles are the owner's hardware templates: editable, and one per tenant can be the default that new
-- devices start from.
ALTER TABLE device_profiles
  ADD COLUMN is_default boolean NOT NULL DEFAULT false,
  ADD COLUMN updated_at timestamptz NOT NULL DEFAULT now();
CREATE UNIQUE INDEX device_profiles_one_default ON device_profiles (tenant_id) WHERE is_default;
