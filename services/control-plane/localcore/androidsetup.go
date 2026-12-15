package localcore

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/piyasak/androidservice/adapters/avd"
	"github.com/piyasak/androidservice/adapters/avd/sdksetup"
)

// First-launch Android setup (ADR 0006 §10): the desktop UI shows Google's licences, the owner accepts them,
// and the core downloads platform-tools, the emulator and one system image into the SDK folder. These routes
// live under /desktop/, which only the webview's asset server reaches (UIHandler); they are not part of the
// control-plane API and are never served on a network listener.

const planTTL = 10 * time.Minute

type androidSetup struct {
	opts    sdksetup.Options
	accFile string
	onDone  func()
	// accel reports whether the installed emulator can use hardware acceleration (nil: not checked).
	accel     func(context.Context) (bool, string)
	accelHelp string

	mu       sync.Mutex
	plan     *sdksetup.Plan
	planAt   time.Time
	running  bool
	cancel   context.CancelFunc
	progress sdksetup.Progress
	lastErr  string
	wg       sync.WaitGroup
}

type setupLicense struct {
	sdksetup.License
	Accepted bool `json:"accepted"`
}

type setupStatus struct {
	// State is installed, needs_setup, installing, unavailable (the plan could not be fetched) or unsupported.
	State    string             `json:"state"`
	SDKRoot  string             `json:"sdk_root"`
	Missing  []string           `json:"missing"`
	Packages []sdksetup.Package `json:"packages"`
	Licenses []setupLicense     `json:"licenses"`
	Bytes    int64              `json:"bytes"`
	Progress *sdksetup.Progress `json:"progress,omitempty"`
	Error    string             `json:"error,omitempty"`
	// Accel is the emulator's hardware acceleration check, once installed: Android cannot run without it.
	Accel *accelStatus `json:"accel,omitempty"`
}

type accelStatus struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
	Help    string `json:"help,omitempty"`
}

func (s *androidSetup) status(ctx context.Context) setupStatus {
	st := setupStatus{SDKRoot: s.opts.SDKRoot, Missing: sdksetup.Missing(s.opts.SDKRoot, s.opts.GOOS, s.opts.GOARCH),
		Packages: []sdksetup.Package{}, Licenses: []setupLicense{}}
	if st.Missing == nil {
		st.Missing = []string{}
	}
	s.mu.Lock()
	running, prog, lastErr := s.running, s.progress, s.lastErr
	s.mu.Unlock()
	st.Error = lastErr
	if running {
		st.State, st.Progress = "installing", &prog
		return st
	}
	if len(st.Missing) == 0 {
		st.State = "installed"
		if s.accel != nil {
			ok, msg := s.accel(ctx)
			st.Accel = &accelStatus{OK: ok, Message: msg}
			if !ok {
				st.Accel.Help = s.accelHelp
			}
		}
		return st
	}
	if sdksetup.ABI(s.opts.GOARCH) == "" {
		st.State, st.Error = "unsupported", "this computer's CPU has no Android system image"
		return st
	}
	plan, err := s.currentPlan(ctx)
	if err != nil {
		st.State, st.Error = "unavailable", "Could not reach Google's download server: "+err.Error()
		return st
	}
	acc, _ := sdksetup.Accepted(s.accFile)
	un := map[string]bool{}
	for _, l := range sdksetup.Unaccepted(plan, acc) {
		un[l.ID] = true
	}
	st.State, st.Packages, st.Bytes = "needs_setup", plan.Packages, plan.Bytes
	for _, l := range plan.Licenses {
		st.Licenses = append(st.Licenses, setupLicense{License: l, Accepted: !un[l.ID]})
	}
	return st
}

func (s *androidSetup) currentPlan(ctx context.Context) (sdksetup.Plan, error) {
	s.mu.Lock()
	if s.plan != nil && time.Since(s.planAt) < planTTL {
		p := *s.plan
		s.mu.Unlock()
		return p, nil
	}
	s.mu.Unlock()
	pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	p, err := sdksetup.FetchPlan(pctx, s.opts)
	if err != nil {
		return p, err
	}
	s.mu.Lock()
	s.plan, s.planAt = &p, time.Now()
	s.mu.Unlock()
	return p, nil
}

type installRequest struct {
	Accepted []struct {
		ID     string `json:"id"`
		SHA256 string `json:"sha256"`
	} `json:"accepted"`
}

// errSetup is a structured error for the setup routes (same shape as the API's errors).
type errSetup struct {
	status        int
	code, message string
}

func (e errSetup) Error() string { return e.message }

// start checks that every licence of the current plan is accepted (now, in req, or before), records the new
// acceptances and starts the install in the background.
func (s *androidSetup) start(runCtx context.Context, req installRequest) error {
	s.mu.Lock()
	busy := s.running
	s.mu.Unlock()
	if busy {
		return errSetup{http.StatusConflict, "setup_running", "Android setup is already running"}
	}
	if len(sdksetup.Missing(s.opts.SDKRoot, s.opts.GOOS, s.opts.GOARCH)) == 0 {
		return errSetup{http.StatusConflict, "already_installed", "Android is already set up"}
	}
	plan, err := s.currentPlan(runCtx)
	if err != nil {
		return errSetup{http.StatusBadGateway, "download_unavailable", "Could not reach Google's download server: " + err.Error()}
	}
	acc, err := sdksetup.Accepted(s.accFile)
	if err != nil {
		return err
	}
	var fresh []sdksetup.Acceptance
	now := time.Now().UTC()
	for _, a := range req.Accepted {
		for _, l := range plan.Licenses {
			if l.ID == a.ID && l.SHA256 == a.SHA256 {
				fresh = append(fresh, sdksetup.Acceptance{ID: l.ID, SHA256: l.SHA256, AcceptedAt: now})
			}
		}
	}
	if un := sdksetup.Unaccepted(plan, append(acc, fresh...)); len(un) > 0 {
		return errSetup{http.StatusBadRequest, "licence_not_accepted", "Accept the licence " + un[0].ID + " first"}
	}
	if len(fresh) > 0 {
		if err := sdksetup.Record(s.accFile, fresh...); err != nil {
			return err
		}
		acc = append(acc, fresh...)
	}
	ctx, cancel := context.WithCancel(runCtx)
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		cancel()
		return errSetup{http.StatusConflict, "setup_running", "Android setup is already running"}
	}
	s.running, s.cancel, s.lastErr = true, cancel, ""
	s.progress = sdksetup.Progress{Phase: "download", Total: plan.Bytes}
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		defer cancel()
		t0 := time.Now()
		err := sdksetup.Install(ctx, s.opts, plan, acc, func(p sdksetup.Progress) {
			s.mu.Lock()
			s.progress = p
			s.mu.Unlock()
		})
		s.mu.Lock()
		s.running, s.cancel, s.plan = false, nil, nil
		switch {
		case errors.Is(err, context.Canceled):
			s.lastErr = "Setup was cancelled. Nothing was half-installed; start it again any time."
		case err != nil:
			s.lastErr = err.Error()
		}
		s.mu.Unlock()
		if err != nil {
			slog.Warn("android setup failed", "err", err)
			return
		}
		slog.Info("android setup installed", "bytes", plan.Bytes, "took", time.Since(t0).Round(time.Second))
		if s.onDone != nil {
			s.onDone()
		}
	}()
	return nil
}

func (s *androidSetup) stop() {
	s.mu.Lock()
	if s.cancel != nil {
		s.cancel()
	}
	s.mu.Unlock()
}

func (s *androidSetup) wait() { s.wg.Wait() }

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeSetupErr(w http.ResponseWriter, err error) {
	var e errSetup
	if !errors.As(err, &e) {
		slog.Warn("android setup request failed", "err", err)
		e = errSetup{http.StatusInternalServerError, "internal", "Android setup failed: " + err.Error()}
	}
	writeJSON(w, e.status, map[string]any{"error": map[string]string{"code": e.code, "message": e.message}})
}

// serveSetup handles /desktop/android-sdk (GET status), /install and /cancel (POST, JSON).
func (c *Core) serveSetup(w http.ResponseWriter, r *http.Request) {
	s := c.setup
	switch {
	case r.URL.Path == "/desktop/android-sdk" && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, s.status(r.Context()))
	case r.URL.Path == "/desktop/android-sdk/install" && r.Method == http.MethodPost:
		// JSON only: a cross-site form post cannot set this content type without a preflight.
		if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
			writeSetupErr(w, errSetup{http.StatusUnsupportedMediaType, "bad_request", "send JSON"})
			return
		}
		var req installRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
			writeSetupErr(w, errSetup{http.StatusBadRequest, "bad_request", "invalid JSON body"})
			return
		}
		if err := s.start(c.runCtx, req); err != nil {
			writeSetupErr(w, err)
			return
		}
		writeJSON(w, http.StatusAccepted, s.status(r.Context()))
	case r.URL.Path == "/desktop/android-sdk/cancel" && r.Method == http.MethodPost:
		s.stop()
		writeJSON(w, http.StatusAccepted, map[string]bool{"cancelling": true})
	default:
		writeSetupErr(w, errSetup{http.StatusNotFound, "not_found", "not found"})
	}
}

func (c *Core) newSetup() *androidSetup {
	return &androidSetup{
		opts:    sdksetup.Options{SDKRoot: c.avd.SDKRoot(), BaseURL: c.opts.AndroidRepoURL, GOOS: runtime.GOOS, GOARCH: runtime.GOARCH},
		accFile: filepath.Join(c.opts.DataDir, "android-sdk-licences.json"),
		accel:   c.avd.Accel,
		accelHelp: map[string]string{"windows": avd.WindowsAccelHelp,
			"darwin": "DroidFleet needs an Apple Silicon Mac (Hypervisor.framework)."}[runtime.GOOS],
		onDone: func() {
			c.avd.Refresh()
			c.agentMu.Lock()
			a := c.agent
			c.agentMu.Unlock()
			if a != nil {
				a.Reprobe()
			}
		},
	}
}
