-- A profile made from a built-in hardware preset (adapters.HardwarePresets) records the preset id, so the UI
-- can show its class. '' means a custom profile. Presets describe hardware only, never a device identity.
ALTER TABLE device_profiles ADD COLUMN preset text NOT NULL DEFAULT ''
  CHECK (preset = '' OR preset ~ '^[a-z0-9-]{1,40}$');
