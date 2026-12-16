-- The rest of a hardware template: cameras, sensors, GPS, battery, audio, keyboard and screen behaviour
-- (adapters.Peripherals). NULL means the engine's own defaults, as for templates made before this column.
-- Templates made from a built-in preset get the preset's peripherals at the next control-plane start.
ALTER TABLE device_profiles ADD COLUMN hardware jsonb;
