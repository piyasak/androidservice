// Package contracts holds wire types shared by the control plane and workers.
package contracts

import (
	"encoding/json"
	"time"

	"github.com/piyasak/androidservice/adapters"
)

// Operation kinds dispatched to workers.
const (
	OpDeviceCreate  = "device.create"
	OpDeviceStart   = "device.start"
	OpDeviceStop    = "device.stop"
	OpDeviceRestart = "device.restart"
	OpDeviceDelete  = "device.delete"
	OpAppInstall    = "app.install"
	OpAppLaunch     = "app.launch"
	OpAppStop       = "app.stop"
	OpSnapshot      = "device.snapshot"
	OpRestore       = "device.restore"
	OpInspectScreen = "device.inspect_screen"
	OpInput         = "device.input"
	OpRunExecute    = "run.execute"
	OpSetConditions = "device.conditions"
)

// Resources measured on the worker host (never advertised numbers).
type Resources struct {
	CPUCount         int     `json:"cpu_count"`
	Load1            float64 `json:"load1"`
	MemTotalMB       int     `json:"mem_total_mb"`
	MemAvailableMB   int     `json:"mem_available_mb"`
	DiskFreeMB       int     `json:"disk_free_mb"`
	SchedulableMemMB int     `json:"schedulable_mem_mb"` // after reserve (20% default) or simulated capacity
	Simulated        bool    `json:"simulated"`          // true when only the mock engine is enabled
	ReservePct       int     `json:"reserve_pct"`
}

// EnrollRequest exchanges a one-time enrollment token for a worker credential.
type EnrollRequest struct {
	Token    string            `json:"token"`
	Name     string            `json:"name"`
	Hostname string            `json:"hostname"`
	OS       string            `json:"os"`
	Arch     string            `json:"arch"`
	Version  string            `json:"version"`
	Labels   map[string]string `json:"labels,omitempty"`
}

// EnrollResponse returns the credential exactly once.
type EnrollResponse struct {
	WorkerID   string    `json:"worker_id"`
	TenantID   string    `json:"tenant_id"`
	Credential string    `json:"credential"`
	ExpiresAt  time.Time `json:"expires_at"`
}

// HeartbeatRequest reports liveness, capability negotiation and inventory.
type HeartbeatRequest struct {
	Version      string                  `json:"version"`
	Hostname     string                  `json:"hostname"`
	OS           string                  `json:"os"`
	Arch         string                  `json:"arch"`
	Resources    Resources               `json:"resources"`
	Capabilities []adapters.Capabilities `json:"capabilities"`
	Inventory    []InventoryItem         `json:"inventory"`
}

// InventoryItem is the observed state of one device on the worker.
type InventoryItem struct {
	DeviceID string            `json:"device_id"`
	Engine   string            `json:"engine"`
	Observed adapters.Observed `json:"observed"`
}

// HeartbeatResponse tells the worker about drain and revocation.
type HeartbeatResponse struct {
	Draining          bool      `json:"draining"`
	ServerTime        time.Time `json:"server_time"`
	HeartbeatInterval int       `json:"heartbeat_interval_s"`
	CredentialExpires time.Time `json:"credential_expires_at"`
}

// Operation is a claimed unit of work.
type Operation struct {
	ID            string          `json:"id"`
	Kind          string          `json:"kind"`
	DeviceID      string          `json:"device_id,omitempty"`
	Engine        string          `json:"engine,omitempty"`
	FencingToken  int64           `json:"fencing_token"`
	Attempt       int             `json:"attempt"`
	LeaseExpires  time.Time       `json:"lease_expires_at"`
	CorrelationID string          `json:"correlation_id"`
	Payload       json.RawMessage `json:"payload"`
}

// DevicePayload accompanies device lifecycle operations.
type DevicePayload struct {
	Spec       adapters.Spec `json:"spec"`
	SnapshotID string        `json:"snapshot_id,omitempty"`
}

// AppPayload accompanies app operations. The worker downloads via DownloadURL and verifies SHA256.
type AppPayload struct {
	AppID       string `json:"app_id"`
	PackageName string `json:"package_name"`
	SHA256      string `json:"sha256"`
	DownloadURL string `json:"download_url,omitempty"`
}

// InputPayload for synchronous control operations.
type InputPayload struct {
	Event adapters.InputEvent `json:"event"`
}

// ConditionsPayload changes a running device's conditions (only the fields set).
type ConditionsPayload struct {
	Conditions adapters.Conditions `json:"conditions"`
}

// RunPayload carries the immutable workflow version for one device.
type RunPayload struct {
	RunID         string          `json:"run_id"`
	RunDeviceID   string          `json:"run_device_id"`
	WorkflowVerID string          `json:"workflow_version_id"`
	Graph         json.RawMessage `json:"graph"`
	Inputs        map[string]any  `json:"inputs"`
	LeaseID       string          `json:"lease_id"`
	LeaseToken    int64           `json:"lease_token"`
	ApprovedApps  []string        `json:"approved_apps"`
}

// CompleteRequest finishes an operation. FencingToken must match the current claim.
type CompleteRequest struct {
	FencingToken int64              `json:"fencing_token"`
	Status       string             `json:"status"` // succeeded, failed
	ErrorCode    string             `json:"error_code,omitempty"`
	ErrorMessage string             `json:"error_message,omitempty"`
	Observed     *adapters.Observed `json:"observed,omitempty"`
	Result       json.RawMessage    `json:"result,omitempty"`
}

// StepReport is sent by the executor for every step attempt.
type StepReport struct {
	OperationID  string         `json:"operation_id"`
	FencingToken int64          `json:"fencing_token"`
	RunDeviceID  string         `json:"run_device_id"`
	NodeID       string         `json:"node_id"`
	NodeType     string         `json:"node_type"`
	Seq          int            `json:"seq"`
	Attempt      int            `json:"attempt"`
	Status       string         `json:"status"`
	Output       map[string]any `json:"output,omitempty"`
	Error        string         `json:"error,omitempty"`
	ArtifactID   string         `json:"artifact_id,omitempty"`
}

// StepReportResponse tells the executor whether to continue.
type StepReportResponse struct {
	Cancel   bool   `json:"cancel"`
	StepID   string `json:"step_id"`
	Decision string `json:"decision,omitempty"` // for human_approval polling: approved/rejected/pending
}

// LinkMessage is exchanged over the worker link websocket (JSON text frames).
type LinkMessage struct {
	Type      string               `json:"type"` // wake, stream.start, stream.stop, input, input.ack, stream.error, cancel
	SessionID string               `json:"session_id,omitempty"`
	DeviceID  string               `json:"device_id,omitempty"`
	FPS       int                  `json:"fps,omitempty"`
	Record    bool                 `json:"record,omitempty"`
	Event     *adapters.InputEvent `json:"event,omitempty"`
	Error     string               `json:"error,omitempty"`
	Recorded  *RecordedStep        `json:"recorded,omitempty"`
	Seq       int64                `json:"seq,omitempty"`
}

// RecordedStep is produced by the worker while recording; secrets are redacted at the source.
type RecordedStep struct {
	Type     string         `json:"type"` // tap, type_text, type_secret, swipe, key
	Params   map[string]any `json:"params"`
	Redacted bool           `json:"redacted"`
}

// FrameHeader prefixes binary frames on the link: [2-byte header length][JSON header][JPEG bytes].
type FrameHeader struct {
	SessionID string `json:"s"`
	Seq       int64  `json:"n"`
	TS        int64  `json:"t"` // unix ms when captured on the worker
	Width     int    `json:"w"`
	Height    int    `json:"h"`
	CT        string `json:"ct"`
}
