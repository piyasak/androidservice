// Package adapters defines the runtime adapter contract shared by every Android runtime (PRD §6).
package adapters

import (
	"context"
	"errors"
	"fmt"
	"regexp"
)

// Engine names. Mock devices are always labeled as such in API and UI.
const (
	EngineMock       = "mock"
	EngineRedroid    = "redroid"
	EngineCuttlefish = "cuttlefish"
	EngineAVD        = "avd"
	EngineADB        = "adb"
)

// Device states (PRD §6). Unknown is used when heartbeats are lost instead of falsely reporting stopped.
const (
	StatePending      = "pending"
	StateProvisioning = "provisioning"
	StateStopped      = "stopped"
	StateStarting     = "starting"
	StateRunning      = "running"
	StateStopping     = "stopping"
	StateError        = "error"
	StateDeleting     = "deleting"
	StateDeleted      = "deleted"
	StateUnknown      = "unknown"
)

// ErrorCode classifies adapter failures so the control plane can decide on retry/quarantine.
type ErrorCode string

const (
	CodeUnsupported  ErrorCode = "unsupported"
	CodeNotFound     ErrorCode = "not_found"
	CodeInvalid      ErrorCode = "invalid_argument"
	CodeTimeout      ErrorCode = "timeout"
	CodeUnavailable  ErrorCode = "unavailable"
	CodeConflict     ErrorCode = "conflict"
	CodeHashMismatch ErrorCode = "hash_mismatch"
	CodeInternal     ErrorCode = "internal"
)

// Error is the typed adapter error.
type Error struct {
	Code    ErrorCode
	Op      string
	Message string
	Err     error
}

func (e *Error) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: %s: %s: %v", e.Op, e.Code, e.Message, e.Err)
	}
	return fmt.Sprintf("%s: %s: %s", e.Op, e.Code, e.Message)
}
func (e *Error) Unwrap() error { return e.Err }

// Is lets errors.Is(err, ErrUnsupported) match any unsupported error.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Op == "" && t.Code == e.Code
}

// Sentinels for errors.Is.
var (
	ErrUnsupported = &Error{Code: CodeUnsupported}
	ErrNotFound    = &Error{Code: CodeNotFound}
	ErrInvalid     = &Error{Code: CodeInvalid}
)

// Errf builds a typed error.
func Errf(code ErrorCode, op, format string, a ...any) *Error {
	return &Error{Code: code, Op: op, Message: fmt.Sprintf(format, a...)}
}

// Unsupported is the explicit error for operations an engine cannot perform.
func Unsupported(engine, op, reason string) *Error {
	return &Error{Code: CodeUnsupported, Op: op, Message: engine + ": " + reason}
}

// CodeOf extracts the code of an adapter error (internal when untyped, timeout for deadline errors).
func CodeOf(err error) ErrorCode {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return CodeTimeout
	}
	return CodeInternal
}

// Capabilities is the result of probing a host for one engine (capability negotiation).
type Capabilities struct {
	Engine      string   `json:"engine"`
	Supported   bool     `json:"supported"`
	Reasons     []string `json:"reasons"`
	ABIs        []string `json:"abis"`
	MaxCPU      int      `json:"max_cpu"`
	MaxRAMMB    int      `json:"max_ram_mb"`
	MaxWidth    int      `json:"max_width"`
	MaxHeight   int      `json:"max_height"`
	Snapshot    bool     `json:"snapshot"`
	StreamJPEG  bool     `json:"stream_jpeg"`
	WebRTC      bool     `json:"webrtc"`
	UITree      bool     `json:"ui_tree"`
	ImageMatch  bool     `json:"image_match"`
	Simulated   bool     `json:"simulated"`
	AndroidVers []string `json:"android_versions"`
	// Honors lists the hardware dimensions (HWCPU, HWRAM, HWDisk, HWDisplay) the engine enforces on a device.
	Honors []string `json:"honors,omitempty"`
	// Conditions lists the runtime conditions (CondNetwork, CondBattery, ...) the engine can set on a running device.
	Conditions []string `json:"conditions,omitempty"`
}

// Spec is the requested virtual hardware profile. It describes capabilities, never a real hardware identity.
type Spec struct {
	CPUCores       int    `json:"cpu_cores"`
	RAMMB          int    `json:"ram_mb"`
	DiskGB         int    `json:"disk_gb"`
	Width          int    `json:"width"`
	Height         int    `json:"height"`
	DPI            int    `json:"dpi"`
	ABI            string `json:"abi"`
	AndroidVersion string `json:"android_version"`
	ImageRef       string `json:"image_ref"`
	// FreshStart makes a device cloned from a snapshot boot from its saved state every time and discard
	// whatever was done on it at the next start. Only engines implementing FreshStarter honour it.
	FreshStart bool `json:"fresh_start,omitempty"`
	// Hardware is the rest of the template's hardware (cameras, sensors, screen behaviour). Nil: the engine's
	// defaults, as for devices made before templates had peripherals.
	Hardware *Peripherals `json:"hardware,omitempty"`
	// Labels carry adapter options (e.g. mock failure injection). Never used to fake hardware identity.
	Labels map[string]string `json:"labels,omitempty"`
}

// Validate checks a spec against probed capabilities and returns every violated constraint.
func (s Spec) Validate(c Capabilities) []string {
	var out []string
	if !c.Supported {
		out = append(out, fmt.Sprintf("engine %s not supported on this worker: %v", c.Engine, c.Reasons))
		return out
	}
	abiOK := false
	for _, a := range c.ABIs {
		if a == s.ABI {
			abiOK = true
		}
	}
	if !abiOK {
		out = append(out, fmt.Sprintf("abi %s not supported (supported: %v)", s.ABI, c.ABIs))
	}
	if c.MaxCPU > 0 && s.CPUCores > c.MaxCPU {
		out = append(out, fmt.Sprintf("cpu_cores %d exceeds worker max %d", s.CPUCores, c.MaxCPU))
	}
	if c.MaxRAMMB > 0 && s.RAMMB > c.MaxRAMMB {
		out = append(out, fmt.Sprintf("ram_mb %d exceeds worker max %d", s.RAMMB, c.MaxRAMMB))
	}
	if c.MaxWidth > 0 && (s.Width > c.MaxWidth || s.Height > c.MaxHeight) {
		out = append(out, fmt.Sprintf("display %dx%d exceeds max %dx%d", s.Width, s.Height, c.MaxWidth, c.MaxHeight))
	}
	if s.Hardware != nil {
		out = append(out, s.Hardware.Validate()...)
	}
	if len(c.AndroidVers) > 0 && s.AndroidVersion != "" {
		ok := false
		for _, v := range c.AndroidVers {
			if v == s.AndroidVersion {
				ok = true
			}
		}
		if !ok {
			out = append(out, fmt.Sprintf("android_version %s not available (available: %v)", s.AndroidVersion, c.AndroidVers))
		}
	}
	return out
}

// Observed is the adapter's view of a device: what actually exists, not what was requested.
type Observed struct {
	ID       string `json:"id"`
	State    string `json:"state"`
	Spec     Spec   `json:"spec"`
	Endpoint string `json:"endpoint,omitempty"` // loopback-only ADB endpoint for real adapters
	Message  string `json:"message,omitempty"`
}

// InputEvent is a remote-control or workflow input. Coordinates are in device pixels.
type InputEvent struct {
	Type       string `json:"type"` // tap, swipe, text, key
	X          int    `json:"x,omitempty"`
	Y          int    `json:"y,omitempty"`
	X2         int    `json:"x2,omitempty"`
	Y2         int    `json:"y2,omitempty"`
	DurationMS int    `json:"duration_ms,omitempty"`
	Text       string `json:"text,omitempty"`
	Key        string `json:"key,omitempty"` // back, home, enter, recent
}

var allowedKeys = map[string]bool{"back": true, "home": true, "enter": true, "recent": true, "del": true}

// Validate rejects malformed input before it reaches any runtime.
func (e InputEvent) Validate() error {
	switch e.Type {
	case "tap":
		if e.X < 0 || e.Y < 0 || e.X > 10000 || e.Y > 10000 {
			return Errf(CodeInvalid, "input", "tap coordinates out of range")
		}
	case "swipe":
		if e.X < 0 || e.Y < 0 || e.X2 < 0 || e.Y2 < 0 || e.DurationMS < 0 || e.DurationMS > 10000 {
			return Errf(CodeInvalid, "input", "swipe parameters out of range")
		}
	case "text":
		if len(e.Text) == 0 || len(e.Text) > 1024 {
			return Errf(CodeInvalid, "input", "text length must be 1..1024")
		}
	case "key":
		if !allowedKeys[e.Key] {
			return Errf(CodeInvalid, "input", "key %q not allowed", e.Key)
		}
	default:
		return Errf(CodeInvalid, "input", "unknown input type %q", e.Type)
	}
	return nil
}

// UINode is one element of the accessibility tree. Text is untrusted screen content.
type UINode struct {
	ResourceID  string   `json:"resource_id,omitempty"`
	Text        string   `json:"text,omitempty"`
	ContentDesc string   `json:"content_desc,omitempty"`
	Class       string   `json:"class,omitempty"`
	Bounds      [4]int   `json:"bounds"` // left, top, right, bottom
	Clickable   bool     `json:"clickable"`
	Password    bool     `json:"password"`
	Enabled     bool     `json:"enabled"`
	Children    []UINode `json:"children,omitempty"`
}

// Flatten returns the nodes depth-first.
func (n UINode) Flatten() []UINode {
	out := []UINode{n}
	for _, c := range n.Children {
		out = append(out, c.Flatten()...)
	}
	return out
}

// Contains reports whether the point is inside the node bounds.
func (n UINode) Contains(x, y int) bool {
	return x >= n.Bounds[0] && x < n.Bounds[2] && y >= n.Bounds[1] && y < n.Bounds[3]
}

// Center of the node.
func (n UINode) Center() (int, int) {
	return (n.Bounds[0] + n.Bounds[2]) / 2, (n.Bounds[1] + n.Bounds[3]) / 2
}

// Frame is one screen image.
type Frame struct {
	ContentType string `json:"content_type"`
	Data        []byte `json:"-"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
}

// AppRef identifies an approved APK the worker already verified by SHA-256.
type AppRef struct {
	PackageName string `json:"package_name"`
	SHA256      string `json:"sha256"`
	Path        string `json:"path,omitempty"` // local file on the worker, verified before install
}

// Runtime is implemented by every adapter. All methods must honour ctx deadlines and return *Error values.
type Runtime interface {
	Engine() string
	Probe(ctx context.Context) Capabilities
	Create(ctx context.Context, id string, spec Spec) (Observed, error)
	Start(ctx context.Context, id string) (Observed, error)
	Stop(ctx context.Context, id string) (Observed, error)
	Delete(ctx context.Context, id string) error
	Inspect(ctx context.Context, id string) (Observed, error)
	List(ctx context.Context) ([]Observed, error)
	InstallApp(ctx context.Context, id string, app AppRef) error
	LaunchApp(ctx context.Context, id, pkg string) error
	StopApp(ctx context.Context, id, pkg string) error
	Input(ctx context.Context, id string, ev InputEvent) error
	Screenshot(ctx context.Context, id string) (Frame, error)
	UITree(ctx context.Context, id string) (UINode, error)
	// Stream emits frames until ctx is cancelled. Adapters without native streaming use screenshot polling.
	Stream(ctx context.Context, id string, fps int, out chan<- Frame) error
	Snapshot(ctx context.Context, id, snapshotID string) error
	Restore(ctx context.Context, id, snapshotID string) (Observed, error)
}

// FreshStarter is implemented by adapters that can run a device in "fresh on every start" mode.
type FreshStarter interface {
	SetFreshStart(id string, on bool) error
}

var (
	reDeviceID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)
	rePackage  = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]*(\.[a-zA-Z][a-zA-Z0-9_]*)+$`)
	reSHA256   = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// ValidID validates identifiers that may reach a command line (device or snapshot ids).
func ValidID(op, id string) error {
	if !reDeviceID.MatchString(id) {
		return Errf(CodeInvalid, op, "invalid identifier")
	}
	return nil
}

// ValidPackage validates an Android package name.
func ValidPackage(op, pkg string) error {
	if !rePackage.MatchString(pkg) || len(pkg) > 255 {
		return Errf(CodeInvalid, op, "invalid package name")
	}
	return nil
}

// ValidSHA256 validates a lowercase hex sha256.
func ValidSHA256(op, h string) error {
	if !reSHA256.MatchString(h) {
		return Errf(CodeInvalid, op, "invalid sha256")
	}
	return nil
}

// PollStream implements Stream on top of Screenshot for adapters without native streaming.
func PollStream(ctx context.Context, r Runtime, id string, fps int, out chan<- Frame) error {
	if fps <= 0 || fps > 10 {
		fps = 2
	}
	t := newTicker(fps)
	defer t.Stop()
	for {
		f, err := r.Screenshot(ctx, id)
		if err != nil {
			return err
		}
		select {
		case out <- f:
		case <-ctx.Done():
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}
