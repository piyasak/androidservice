-- DroidFleet AI initial schema (PRD §8). UUID PKs, timestamptz UTC, tenant_id on tenant-owned rows.
CREATE EXTENSION IF NOT EXISTS pgcrypto;

-- RLS helper: rows are visible when the transaction declared the matching tenant, or is a system task.
CREATE OR REPLACE FUNCTION df_rls_ok(t uuid) RETURNS boolean LANGUAGE sql STABLE AS $$
  SELECT coalesce(current_setting('app.system', true), '') = 'on'
      OR t = nullif(current_setting('app.tenant_id', true), '')::uuid
$$;

CREATE TABLE tenants (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name text NOT NULL,
  slug text NOT NULL UNIQUE CHECK (slug ~ '^[a-z0-9][a-z0-9-]{1,62}$'),
  settings jsonb NOT NULL DEFAULT '{}'::jsonb,
  is_demo boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE users (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  email text NOT NULL UNIQUE,
  display_name text NOT NULL DEFAULT '',
  password_hash text,
  external_id text UNIQUE,
  disabled boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE memberships (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  role text NOT NULL CHECK (role IN ('owner','admin','operator','viewer','auditor')),
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, user_id)
);

CREATE TABLE enrollment_tokens (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  name text NOT NULL,
  token_hash text NOT NULL UNIQUE,
  expires_at timestamptz NOT NULL,
  used_at timestamptz,
  created_by uuid REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE workers (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  name text NOT NULL,
  status text NOT NULL DEFAULT 'offline' CHECK (status IN ('online','offline','revoked')),
  draining boolean NOT NULL DEFAULT false,
  hostname text NOT NULL DEFAULT '',
  os text NOT NULL DEFAULT '',
  arch text NOT NULL DEFAULT '',
  version text NOT NULL DEFAULT '',
  resources jsonb NOT NULL DEFAULT '{}'::jsonb,
  labels jsonb NOT NULL DEFAULT '{}'::jsonb,
  last_heartbeat_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, name),
  UNIQUE (tenant_id, id)
);
CREATE INDEX workers_heartbeat_idx ON workers (status, last_heartbeat_at);

CREATE TABLE worker_credentials (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  worker_id uuid NOT NULL REFERENCES workers(id) ON DELETE CASCADE,
  secret_hash text NOT NULL UNIQUE,
  expires_at timestamptz NOT NULL,
  revoked_at timestamptz,
  last_used_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE worker_capabilities (
  tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  worker_id uuid NOT NULL REFERENCES workers(id) ON DELETE CASCADE,
  engine text NOT NULL,
  supported boolean NOT NULL,
  reasons jsonb NOT NULL DEFAULT '[]'::jsonb,
  abis text[] NOT NULL DEFAULT '{}',
  details jsonb NOT NULL DEFAULT '{}'::jsonb,
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (worker_id, engine)
);

CREATE TABLE device_profiles (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  name text NOT NULL,
  cpu_cores int NOT NULL CHECK (cpu_cores BETWEEN 1 AND 64),
  ram_mb int NOT NULL CHECK (ram_mb BETWEEN 512 AND 262144),
  disk_gb int NOT NULL CHECK (disk_gb BETWEEN 1 AND 4096),
  width int NOT NULL CHECK (width BETWEEN 240 AND 7680),
  height int NOT NULL CHECK (height BETWEEN 240 AND 7680),
  dpi int NOT NULL CHECK (dpi BETWEEN 72 AND 800),
  abi text NOT NULL CHECK (abi IN ('x86_64','arm64-v8a')),
  android_version text NOT NULL DEFAULT '14',
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, name)
);

CREATE TABLE android_images (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  name text NOT NULL,
  engine text NOT NULL CHECK (engine IN ('mock','redroid','cuttlefish','avd','adb')),
  abi text NOT NULL CHECK (abi IN ('x86_64','arm64-v8a')),
  android_version text NOT NULL,
  source_ref text NOT NULL,
  license_note text NOT NULL DEFAULT '',
  approved boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, name)
);

CREATE TABLE snapshots (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  device_id uuid,
  worker_id uuid REFERENCES workers(id) ON DELETE SET NULL,
  name text NOT NULL,
  engine text NOT NULL,
  status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','ready','failed','deleted')),
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, name)
);

CREATE TABLE devices (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  name text NOT NULL,
  worker_id uuid REFERENCES workers(id) ON DELETE SET NULL,
  profile_id uuid NOT NULL REFERENCES device_profiles(id),
  image_id uuid NOT NULL REFERENCES android_images(id),
  engine text NOT NULL,
  state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','provisioning','stopped','starting','running','stopping','error','deleting','deleted','unknown')),
  desired_state text NOT NULL DEFAULT 'stopped' CHECK (desired_state IN ('stopped','running','deleted')),
  requested_spec jsonb NOT NULL DEFAULT '{}'::jsonb,
  observed_spec jsonb NOT NULL DEFAULT '{}'::jsonb,
  labels jsonb NOT NULL DEFAULT '{}'::jsonb,
  last_error text NOT NULL DEFAULT '',
  quarantined boolean NOT NULL DEFAULT false,
  restart_count int NOT NULL DEFAULT 0,
  restart_window_start timestamptz,
  secrets_used boolean NOT NULL DEFAULT false,
  from_snapshot_id uuid REFERENCES snapshots(id) ON DELETE SET NULL,
  state_changed_at timestamptz NOT NULL DEFAULT now(),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  deleted_at timestamptz
);
CREATE UNIQUE INDEX devices_tenant_name_live ON devices (tenant_id, name) WHERE deleted_at IS NULL;
CREATE INDEX devices_tenant_state_idx ON devices (tenant_id, state);
CREATE INDEX devices_worker_idx ON devices (worker_id) WHERE deleted_at IS NULL;
ALTER TABLE snapshots ADD CONSTRAINT snapshots_device_fk FOREIGN KEY (device_id) REFERENCES devices(id) ON DELETE SET NULL;

CREATE TABLE device_leases (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  device_id uuid NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  holder_kind text NOT NULL,
  holder_id uuid NOT NULL,
  fencing_token bigint NOT NULL,
  expires_at timestamptz NOT NULL,
  released_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX device_leases_active ON device_leases (device_id) WHERE released_at IS NULL;
CREATE SEQUENCE fencing_seq;

CREATE TABLE artifacts (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  kind text NOT NULL CHECK (kind IN ('screenshot','apk','log','report')),
  content_type text NOT NULL,
  size_bytes bigint NOT NULL,
  sha256 text NOT NULL,
  storage_key text NOT NULL,
  run_id uuid,
  device_id uuid,
  created_at timestamptz NOT NULL DEFAULT now(),
  expires_at timestamptz
);
CREATE INDEX artifacts_tenant_idx ON artifacts (tenant_id, created_at DESC);

CREATE TABLE apps (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  package_name text NOT NULL CHECK (package_name ~ '^[a-zA-Z][a-zA-Z0-9_]*(\.[a-zA-Z][a-zA-Z0-9_]*)+$'),
  version_name text NOT NULL DEFAULT '',
  sha256 text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
  size_bytes bigint NOT NULL DEFAULT 0,
  artifact_id uuid REFERENCES artifacts(id) ON DELETE SET NULL,
  approved boolean NOT NULL DEFAULT false,
  approved_by uuid REFERENCES users(id),
  builtin boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, package_name, sha256)
);

CREATE TABLE device_apps (
  tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  device_id uuid NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
  status text NOT NULL CHECK (status IN ('installing','installed','failed','removed')),
  error text NOT NULL DEFAULT '',
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (device_id, app_id)
);

CREATE TABLE workflows (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  name text NOT NULL,
  description text NOT NULL DEFAULT '',
  created_by uuid REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  archived_at timestamptz,
  UNIQUE (tenant_id, name)
);

CREATE TABLE workflow_versions (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  workflow_id uuid NOT NULL REFERENCES workflows(id) ON DELETE CASCADE,
  version int NOT NULL,
  graph jsonb NOT NULL,
  checksum text NOT NULL,
  status text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','published')),
  created_by uuid REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  published_at timestamptz,
  UNIQUE (workflow_id, version)
);
-- Published versions are immutable.
CREATE OR REPLACE FUNCTION df_wv_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF OLD.status = 'published' THEN RAISE EXCEPTION 'published workflow versions are immutable'; END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER workflow_versions_immutable BEFORE UPDATE ON workflow_versions FOR EACH ROW EXECUTE FUNCTION df_wv_immutable();

CREATE TABLE schedules (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  workflow_id uuid NOT NULL REFERENCES workflows(id) ON DELETE CASCADE,
  name text NOT NULL,
  cron text NOT NULL,
  timezone text NOT NULL DEFAULT 'UTC',
  target jsonb NOT NULL DEFAULT '{}'::jsonb,
  concurrency int NOT NULL DEFAULT 1 CHECK (concurrency BETWEEN 1 AND 100),
  enabled boolean NOT NULL DEFAULT true,
  next_run_at timestamptz,
  last_run_at timestamptz,
  created_by uuid REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, name)
);
CREATE INDEX schedules_next_run_idx ON schedules (next_run_at) WHERE enabled;

CREATE TABLE runs (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  workflow_id uuid NOT NULL REFERENCES workflows(id) ON DELETE CASCADE,
  workflow_version_id uuid NOT NULL REFERENCES workflow_versions(id),
  status text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','running','succeeded','failed','partial','cancelling','cancelled')),
  trigger text NOT NULL CHECK (trigger IN ('manual','schedule','api','retry')),
  schedule_id uuid REFERENCES schedules(id) ON DELETE SET NULL,
  scheduled_for timestamptz,
  retry_of uuid REFERENCES runs(id) ON DELETE SET NULL,
  concurrency int NOT NULL DEFAULT 1 CHECK (concurrency BETWEEN 1 AND 100),
  inputs jsonb NOT NULL DEFAULT '{}'::jsonb,
  correlation_id text NOT NULL,
  created_by uuid REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  started_at timestamptz,
  finished_at timestamptz
);
CREATE UNIQUE INDEX runs_schedule_fire ON runs (schedule_id, scheduled_for) WHERE schedule_id IS NOT NULL;
CREATE INDEX runs_tenant_status_idx ON runs (tenant_id, status, created_at DESC);

CREATE TABLE operations (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  kind text NOT NULL,
  worker_id uuid REFERENCES workers(id) ON DELETE SET NULL,
  device_id uuid REFERENCES devices(id) ON DELETE SET NULL,
  status text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','claimed','running','succeeded','failed','cancelled','needs_reconciliation')),
  payload jsonb NOT NULL DEFAULT '{}'::jsonb,
  result jsonb NOT NULL DEFAULT '{}'::jsonb,
  error_code text NOT NULL DEFAULT '',
  error_message text NOT NULL DEFAULT '',
  idempotent boolean NOT NULL DEFAULT true,
  attempts int NOT NULL DEFAULT 0,
  max_attempts int NOT NULL DEFAULT 3 CHECK (max_attempts BETWEEN 1 AND 10),
  fencing_token bigint NOT NULL DEFAULT 0,
  lease_expires_at timestamptz,
  not_before timestamptz NOT NULL DEFAULT now(),
  correlation_id text NOT NULL DEFAULT '',
  created_by uuid REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  claimed_at timestamptz,
  finished_at timestamptz
);
CREATE INDEX operations_claim_idx ON operations (worker_id, status, not_before, created_at);
CREATE INDEX operations_lease_idx ON operations (status, lease_expires_at);
CREATE INDEX operations_tenant_idx ON operations (tenant_id, created_at DESC);

CREATE TABLE run_devices (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  run_id uuid NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  device_id uuid NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','queued','running','waiting_approval','succeeded','failed','cancelled','needs_reconciliation')),
  operation_id uuid REFERENCES operations(id) ON DELETE SET NULL,
  lease_id uuid REFERENCES device_leases(id) ON DELETE SET NULL,
  error text NOT NULL DEFAULT '',
  started_at timestamptz,
  finished_at timestamptz,
  UNIQUE (run_id, device_id)
);
CREATE INDEX run_devices_run_idx ON run_devices (run_id, status);
CREATE INDEX run_devices_device_idx ON run_devices (device_id);

CREATE TABLE step_runs (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  run_id uuid NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  run_device_id uuid NOT NULL REFERENCES run_devices(id) ON DELETE CASCADE,
  node_id text NOT NULL,
  node_type text NOT NULL,
  seq int NOT NULL,
  attempt int NOT NULL DEFAULT 1,
  status text NOT NULL CHECK (status IN ('running','succeeded','failed','skipped','waiting_approval','approved','rejected','cancelled')),
  output jsonb NOT NULL DEFAULT '{}'::jsonb,
  error text NOT NULL DEFAULT '',
  artifact_id uuid REFERENCES artifacts(id) ON DELETE SET NULL,
  decided_by uuid REFERENCES users(id),
  decided_at timestamptz,
  started_at timestamptz NOT NULL DEFAULT now(),
  finished_at timestamptz,
  UNIQUE (run_device_id, seq, attempt)
);

CREATE TABLE audit_events (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id uuid REFERENCES tenants(id) ON DELETE CASCADE,
  actor_type text NOT NULL CHECK (actor_type IN ('user','worker','system')),
  actor_id text NOT NULL,
  action text NOT NULL,
  target_type text NOT NULL DEFAULT '',
  target_id text NOT NULL DEFAULT '',
  outcome text NOT NULL CHECK (outcome IN ('success','denied','failure')),
  request_id text NOT NULL DEFAULT '',
  metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_tenant_idx ON audit_events (tenant_id, created_at DESC);
CREATE OR REPLACE FUNCTION df_audit_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'audit_events is append-only'; END $$;
CREATE TRIGGER audit_events_no_update BEFORE UPDATE ON audit_events FOR EACH ROW EXECUTE FUNCTION df_audit_append_only();

CREATE TABLE alerts (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  severity text NOT NULL CHECK (severity IN ('info','warning','critical')),
  kind text NOT NULL,
  subject_type text NOT NULL,
  subject_id text NOT NULL,
  message text NOT NULL,
  dedupe_key text NOT NULL,
  status text NOT NULL DEFAULT 'open' CHECK (status IN ('open','acknowledged','resolved')),
  acknowledged_by uuid REFERENCES users(id),
  acknowledged_at timestamptz,
  resolved_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX alerts_dedupe_open ON alerts (tenant_id, dedupe_key) WHERE status <> 'resolved';

CREATE TABLE usage_records (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  metric text NOT NULL,
  period_start date NOT NULL,
  quantity numeric NOT NULL DEFAULT 0,
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, metric, period_start)
);

CREATE TABLE entitlements (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  plan text NOT NULL,
  payload jsonb NOT NULL,
  payload_raw text NOT NULL,
  signature text NOT NULL,
  key_id text NOT NULL,
  valid_from timestamptz NOT NULL,
  valid_until timestamptz NOT NULL,
  revoked_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE secret_refs (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  name text NOT NULL CHECK (name ~ '^[a-zA-Z0-9_.-]{1,64}$'),
  ciphertext bytea NOT NULL,
  nonce bytea NOT NULL,
  created_by uuid REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  rotated_at timestamptz,
  UNIQUE (tenant_id, name)
);

CREATE TABLE http_integrations (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  name text NOT NULL,
  base_url text NOT NULL,
  allow_private boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, name)
);

CREATE TABLE ai_proposals (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  device_id uuid NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  goal text NOT NULL,
  proposals jsonb NOT NULL,
  status text NOT NULL DEFAULT 'proposed' CHECK (status IN ('proposed','approved','rejected','executed','failed')),
  created_by uuid REFERENCES users(id),
  decided_by uuid REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE idempotency_keys (
  tenant_id uuid NOT NULL,
  key text NOT NULL,
  user_id uuid,
  method text NOT NULL,
  path text NOT NULL,
  request_hash text NOT NULL,
  status_code int NOT NULL,
  response jsonb NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant_id, key)
);

CREATE TABLE outbox (
  id bigserial PRIMARY KEY,
  msg_id uuid NOT NULL DEFAULT gen_random_uuid() UNIQUE,
  subject text NOT NULL,
  payload jsonb NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  published_at timestamptz
);
CREATE INDEX outbox_unpublished ON outbox (id) WHERE published_at IS NULL;

-- Row level security on tenant-owned tables (defense in depth; backend authorization is primary).
DO $$
DECLARE t text;
BEGIN
  FOREACH t IN ARRAY ARRAY['memberships','enrollment_tokens','workers','worker_credentials','worker_capabilities',
    'device_profiles','android_images','snapshots','devices','device_leases','artifacts','apps','device_apps',
    'workflows','workflow_versions','schedules','runs','operations','run_devices','step_runs','audit_events','alerts',
    'usage_records','entitlements','secret_refs','http_integrations','ai_proposals','idempotency_keys']
  LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
    EXECUTE format('CREATE POLICY tenant_isolation ON %I USING (df_rls_ok(tenant_id)) WITH CHECK (df_rls_ok(tenant_id))', t);
  END LOOP;
END $$;
