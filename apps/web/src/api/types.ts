export type Role = 'owner' | 'admin' | 'operator' | 'viewer' | 'auditor'

export interface Membership {
  id: string
  name: string
  slug: string
  is_demo: boolean
  role: Role
}

export interface Me {
  user: { id: string; email: string }
  memberships: Membership[]
  role_permissions: Record<string, string[]>
}

export type DeviceState = 'pending' | 'provisioning' | 'stopped' | 'starting' | 'running' | 'stopping' | 'error' | 'deleting' | 'deleted' | 'unknown'

export interface DeviceSpec {
  cpu_cores?: number
  ram_mb?: number
  disk_gb?: number
  width?: number
  height?: number
  dpi?: number
  abi?: string
  android_version?: string
  /** Clone discards whatever was done on it at every start. */
  fresh_start?: boolean
  /** Peripherals from the template (absent: the engine's defaults). */
  hardware?: Peripherals | null
}

/** The rest of a hardware template: what the device has and how its screen behaves. Never an identity. */
export interface Peripherals {
  camera_back: 'none' | 'emulated'
  camera_front: 'none' | 'emulated'
  sensors: string[]
  gps: boolean
  battery: boolean
  audio: boolean
  keyboard: boolean
  orientation: 'portrait' | 'landscape'
  navigation: 'gestures' | 'buttons'
  cutout: 'none' | 'notch' | 'punch_hole' | 'corner'
  refresh_hz: number
}

export interface Device {
  id: string
  name: string
  engine: string
  state: DeviceState
  desired_state: string
  worker_id: string | null
  worker_name: string | null
  worker_status: string | null
  profile_id: string
  profile_name: string
  image_id: string
  image_name: string
  requested_spec: DeviceSpec
  observed_spec: DeviceSpec | null
  /** Runtime conditions set since the device last started ({} when none). */
  conditions?: DeviceConditions
  labels: Record<string, string>
  last_error: string | null
  quarantined: boolean
  restart_count: number
  secrets_used: boolean
  from_snapshot_id?: string | null
  state_changed_at: string
  created_at: string
  is_mock: boolean
  recent_operations?: Operation[]
  lease?: { holder_kind: string; holder_id: string; expires_at: string } | null
}

export interface Operation {
  id: string
  kind: string
  status: string
  device_id?: string | null
  worker_id?: string | null
  attempts?: number
  max_attempts?: number
  error_code?: string | null
  error_message?: string | null
  correlation_id?: string
  created_at: string
  finished_at?: string | null
}

export interface Capability {
  engine: string
  supported: boolean
  reasons: string[] | null
  abis: string[] | null
  /** The full probe result, including the engine's limits and the hardware it enforces. */
  details?: CapabilityDetails | null
}

export interface CapabilityDetails {
  max_cpu?: number
  max_ram_mb?: number
  max_width?: number
  max_height?: number
  /** Hardware dimensions the engine enforces: cpu, ram, disk, display. */
  honors?: string[]
  /** Runtime conditions the engine can set on a running device: network, battery, location, orientation. */
  conditions?: string[]
  [key: string]: unknown
}

/** A change to (or the current state of) a running device's conditions. */
export interface DeviceConditions {
  network?: 'full' | 'lte' | '3g' | 'edge' | 'offline'
  battery?: { level: number; charging: boolean; reset?: boolean }
  location?: { lat: number; lon: number }
  orientation?: 'portrait' | 'landscape'
}

export interface Worker {
  id: string
  name: string
  status: 'online' | 'offline' | 'revoked' | string
  draining: boolean
  hostname: string
  os: string
  arch: string
  version: string
  resources: {
    cpu_count?: number
    mem_total_mb?: number
    mem_available_mb?: number
    disk_free_mb?: number
    schedulable_mem_mb?: number
    simulated?: boolean
    load1?: number
  } | null
  labels: Record<string, string>
  last_heartbeat_at: string | null
  created_at: string
  allocated_ram_mb?: number
  device_count?: number
  capabilities?: Capability[]
}

export interface Profile {
  id: string
  name: string
  cpu_cores: number
  ram_mb: number
  disk_gb: number
  width: number
  height: number
  dpi: number
  abi: string
  android_version: string
  /** Built-in hardware preset the profile was made from ('' for a custom profile). */
  preset?: string
  /** The template new devices start from (one per workspace). */
  is_default?: boolean
  /** Devices made from this template (they keep their own copy of its hardware). */
  device_count?: number
  /** Cameras, sensors and screen behaviour; null: each engine's defaults. */
  hardware?: Peripherals | null
}

/** A built-in class of device, described by its hardware only (no make, model or identity). */
export interface HardwarePreset {
  id: string
  name: string
  description: string
  form_factor: 'phone' | 'tablet' | string
  cpu_cores: number
  ram_mb: number
  disk_gb: number
  width: number
  height: number
  dpi: number
  peripherals: Peripherals
}

export interface Image {
  id: string
  name: string
  engine: string
  source_ref: string
  abi: string
  android_version: string
  approved: boolean
  license_note: string | null
}

export interface App {
  id: string
  package_name: string
  version_name: string
  sha256: string
  size_bytes: number
  approved: boolean
  builtin: boolean
  created_at: string
}

export interface DeviceApp {
  app_id: string
  package_name: string
  version_name: string
  sha256: string
  status: string
  error: string | null
  updated_at: string
}

export interface SecretRef {
  id: string
  name: string
  created_at: string
  rotated_at: string | null
}

export interface Integration {
  id: string
  name: string
  base_url: string
  allow_private: boolean
  created_at: string
}

export interface Selector {
  by: 'id' | 'text' | 'desc' | 'image' | 'coords'
  value?: string
  x?: number
  y?: number
}

export interface GraphNode {
  id: string
  type: string
  params?: Record<string, unknown>
  retry?: { max_attempts: number; backoff_ms: number; retry_safe: boolean }
  timeout_ms?: number
  position?: { x: number; y: number }
}

export interface GraphEdge {
  from: string
  to: string
  label?: string
}

export interface GraphInput {
  name: string
  type: string
  required?: boolean
  default?: unknown
}

export interface Graph {
  schema_version: number
  inputs?: GraphInput[]
  nodes: GraphNode[]
  edges: GraphEdge[]
}

export interface Issue {
  node_id?: string
  field?: string
  message: string
}

export interface ParamSpec {
  name: string
  kind: 'string' | 'int' | 'bool' | 'selector' | 'enum' | 'number'
  required: boolean
  min?: number
  max?: number
  enum?: string[]
  max_len?: number
  allow_template?: boolean
}

export interface NodeSpec {
  type: string
  labels: string[]
  idempotent: boolean
  trigger: boolean
  params: ParamSpec[]
}

export interface WorkflowSummary {
  id: string
  name: string
  description: string
  created_at: string
  updated_at: string
  latest_version: number | null
  published_version: number | null
}

export interface WorkflowDetail extends WorkflowSummary {
  versions: { id: string; version: number; status: string; checksum: string; created_at: string; published_at: string | null }[]
  latest: { version: number; status: string; graph: Graph } | null
}

export interface StepRun {
  id: string
  node_id: string
  node_type: string
  seq: number
  attempt: number
  status: string
  output: Record<string, unknown> | null
  error: string | null
  artifact_id: string | null
  started_at: string | null
  finished_at: string | null
}

export interface RunDevice {
  id: string
  device_id: string
  device_name: string
  is_mock: boolean
  status: string
  error: string | null
  started_at: string | null
  finished_at: string | null
  steps: StepRun[]
}

export interface RunSummary {
  id: string
  status: string
  trigger: string
  workflow_id: string
  workflow_name: string
  version: number
  concurrency: number
  correlation_id: string
  created_at: string
  started_at: string | null
  finished_at: string | null
  device_status: Record<string, number> | null
}

export interface RunDetail extends RunSummary {
  inputs: Record<string, unknown>
  graph: Graph
  devices: RunDevice[]
  retry_of: string | null
}

export interface Schedule {
  id: string
  name: string
  workflow_id: string
  cron: string
  timezone: string
  enabled: boolean
  next_run_at: string | null
  last_run_at: string | null
  target: { device_ids?: string[]; labels?: Record<string, string> }
}

export interface Alert {
  id: string
  severity: 'info' | 'warning' | 'critical'
  kind: string
  subject_type: string
  subject_id: string
  message: string
  status: 'open' | 'acknowledged' | 'resolved'
  created_at: string
  resolved_at: string | null
}

export interface AuditEvent {
  id: string
  actor_type: string
  actor_id: string
  actor_label: string
  action: string
  target_type: string
  target_id: string
  outcome: string
  request_id: string
  metadata: Record<string, unknown> | null
  tenant_id?: string
  created_at: string
}

export interface Limits {
  plan: string
  max_devices: number
  max_concurrent_runs: number
  max_workers: number
  features?: string[]
}

export interface Usage {
  limits: Limits
  current: { devices: number; workers: number; concurrent_runs: number }
  records: { metric: string; period_start: string; quantity: number }[]
  billing: string
}

export interface TenantInfo {
  id: string
  name: string
  slug: string
  is_demo: boolean
  settings: Partial<TenantSettings>
}

export interface MetricsSummary {
  devices_by_state: Record<string, number>
  mock_devices: number
  real_devices: number
  workers_by_status: Record<string, number>
  runs_24h: Record<string, number>
  run_devices_24h: Record<string, number>
  open_alerts: number
  start_latency: { samples: number; p50_s: number | null; p95_s: number | null; p99_s: number | null }
  operations_24h: { samples: number; failed: number }
}

export interface AIAction {
  action: string
  selector?: Record<string, unknown>
  text?: string
  key?: string
  rationale: string
  confidence: number
  sensitive: boolean
  policy: 'auto_allowed' | 'requires_approval' | 'blocked'
}

export interface AIProposalSet {
  id: string
  device_id: string
  goal: string
  proposals: AIAction[]
  status: string
  created_at: string
}

export interface TenantSettings {
  artifact_retention_days: number
  ai_enabled: boolean
  reserve_pct: number
}

export type { Page } from './client'
