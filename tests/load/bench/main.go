// Command bench measures control-plane behaviour at 1/5/10/25/50/100 MOCK devices.
//
// What it measures: API + scheduler + queue + worker-protocol latency and throughput for device
// lifecycle and workflow runs. What it does NOT measure: Android boot time, emulator density or
// app behaviour — mock devices run no Android OS. Results are labelled accordingly.
//
// It expects a running control plane whose demo tenant can hold the largest step (use run.sh,
// which provisions a dedicated database, entitlement key and mock worker).
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type client struct {
	base  string
	token string
	http  *http.Client
}

func (c *client) do(method, path string, body any, out any) (int, error) {
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.base+"/api/v1"+path, rdr)
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("%s %s: %d %s", method, path, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	if out != nil && len(b) > 0 {
		return resp.StatusCode, json.Unmarshal(b, out)
	}
	return resp.StatusCode, nil
}

type stats struct {
	N   int     `json:"n"`
	P50 float64 `json:"p50_ms"`
	P95 float64 `json:"p95_ms"`
	Max float64 `json:"max_ms"`
}

func summarize(d []time.Duration) stats {
	if len(d) == 0 {
		return stats{}
	}
	sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
	ms := func(x time.Duration) float64 { return float64(x.Microseconds()) / 1000 }
	q := func(p float64) time.Duration { return d[min(len(d)-1, int(float64(len(d))*p))] }
	return stats{N: len(d), P50: ms(q(0.50)), P95: ms(q(0.95)), Max: ms(d[len(d)-1])}
}

type stepResult struct {
	Devices          int     `json:"devices"`
	CreateToRunning  stats   `json:"create_to_running"`
	AllRunningSec    float64 `json:"all_running_s"`
	InstallAllSec    float64 `json:"install_all_s"`
	RunWallSec       float64 `json:"workflow_run_wall_s"`
	RunDevice        stats   `json:"workflow_per_device"`
	RunSucceeded     int     `json:"run_devices_succeeded"`
	RunFailed        int     `json:"run_devices_failed"`
	TeardownSec      float64 `json:"teardown_s"`
	APIErrors        int     `json:"api_errors"`
	ControlPlaneRSS  int64   `json:"controlplane_rss_kb,omitempty"`
	ControlPlaneCPUs float64 `json:"controlplane_cpu_seconds,omitempty"`
	Error            string  `json:"error,omitempty"`
}

type report struct {
	Label       string       `json:"label"`
	StartedAt   time.Time    `json:"started_at"`
	Host        hostInfo     `json:"host"`
	MockBootMS  int          `json:"mock_boot_ms"`
	Steps       []stepResult `json:"steps"`
	Limitations []string     `json:"limitations"`
}

type hostInfo struct {
	CPUs     int    `json:"cpus"`
	MemTotal string `json:"mem_total"`
	Kernel   string `json:"kernel"`
	GoOS     string `json:"goos"`
}

func main() {
	base := flag.String("url", "http://127.0.0.1:8090", "control plane URL")
	pass := flag.String("password", os.Getenv("DEMO_PASSWORD"), "demo password")
	sizes := flag.String("sizes", "1,5,10,25,50,100", "device counts")
	cpPID := flag.Int("cp-pid", 0, "control plane PID for RSS/CPU sampling (optional)")
	bootMS := flag.Int("mock-boot-ms", 300, "MOCK_BOOT_MS configured on the worker (for the report)")
	out := flag.String("out", "", "write JSON results here")
	timeout := flag.Duration("step-timeout", 5*time.Minute, "per-step timeout")
	flag.Parse()

	c := &client{base: strings.TrimRight(*base, "/"), http: &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 64}}}
	var login struct {
		AccessToken string `json:"access_token"`
	}
	if _, err := c.do("POST", "/auth/login", map[string]string{"email": "admin@demo.local", "password": *pass}, &login); err != nil {
		fatal(err)
	}
	c.token = login.AccessToken
	profile, image, app, wf := catalog(c)

	rep := report{Label: "control-plane benchmark with MOCK devices (no Android OS executed)", StartedAt: time.Now().UTC(), Host: host(), MockBootMS: *bootMS,
		Limitations: []string{
			"Mock devices simulate lifecycle and a synthetic app in-process on the worker; no emulator runs.",
			"Numbers reflect control-plane, PostgreSQL, queue and worker-protocol overhead plus the configured mock boot delay.",
			"Real emulator density and boot latency must be measured on KVM/binder-capable hosts (see docs/benchmarks.md).",
			"Single host: control plane, PostgreSQL, worker and this driver share CPU and memory.",
		}}
	for _, s := range strings.Split(*sizes, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil || n < 1 {
			fatal(fmt.Errorf("bad size %q", s))
		}
		fmt.Fprintf(os.Stderr, "== %d devices\n", n)
		r := runStep(c, n, profile, image, app, wf, *timeout)
		if *cpPID > 0 {
			r.ControlPlaneRSS, r.ControlPlaneCPUs = procStats(*cpPID)
		}
		rep.Steps = append(rep.Steps, r)
		b, _ := json.Marshal(r)
		fmt.Fprintln(os.Stderr, string(b))
		if r.Error != "" {
			break
		}
	}
	b, _ := json.MarshalIndent(rep, "", "  ")
	if *out != "" {
		if err := os.WriteFile(*out, b, 0o644); err != nil {
			fatal(err)
		}
	}
	fmt.Println(string(b))
	printTable(rep)
}

func catalog(c *client) (profile, image, app, wf string) {
	var list struct {
		Items []map[string]any `json:"items"`
	}
	pick := func(path, key, val string) string {
		list.Items = nil
		if _, err := c.do("GET", path, nil, &list); err != nil {
			fatal(err)
		}
		for _, it := range list.Items {
			if it[key] == val {
				return it["id"].(string)
			}
		}
		fatal(fmt.Errorf("%s: %s=%s not found", path, key, val))
		return ""
	}
	return pick("/profiles", "name", "phone-small"), pick("/images", "name", "mock-android-14-x86_64"),
		pick("/apps", "package_name", "com.droidfleet.synthetic"), pick("/workflows", "name", "Synthetic login and add items")
}

func runStep(c *client, n int, profile, image, app, wf string, timeout time.Duration) (r stepResult) {
	r.Devices = n
	deadline := time.Now().Add(timeout)
	label := fmt.Sprintf("bench-%d-%d", n, time.Now().Unix())
	type dev struct {
		id      string
		created time.Time
		running time.Duration
	}
	devs := make([]*dev, n)
	var mu sync.Mutex
	var wg sync.WaitGroup
	start := time.Now()
	sem := make(chan struct{}, 16)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			var out struct {
				Device struct {
					ID string `json:"id"`
				} `json:"device"`
			}
			t := time.Now()
			_, err := c.do("POST", "/devices", map[string]any{"name": fmt.Sprintf("%s-%03d", label, i), "profile_id": profile, "image_id": image, "start": true,
				"labels": map[string]string{"bench": label}}, &out)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				r.APIErrors++
				if r.Error == "" {
					r.Error = err.Error()
				}
				return
			}
			devs[i] = &dev{id: out.Device.ID, created: t}
		}(i)
	}
	wg.Wait()
	if r.Error != "" {
		cleanup(c, label)
		return r
	}
	// Poll until all running.
	pending := n
	for pending > 0 && time.Now().Before(deadline) {
		var page struct {
			Items []struct {
				ID    string `json:"id"`
				State string `json:"state"`
			} `json:"items"`
		}
		if _, err := c.do("GET", "/devices?limit=200&label=bench="+label, nil, &page); err != nil {
			r.APIErrors++
		}
		now := time.Now()
		state := map[string]string{}
		for _, it := range page.Items {
			state[it.ID] = it.State
		}
		pending = 0
		for _, d := range devs {
			if d.running == 0 && state[d.id] == "running" {
				d.running = now.Sub(d.created)
			}
			if d.running == 0 {
				pending++
			}
		}
		if pending > 0 {
			time.Sleep(100 * time.Millisecond)
		}
	}
	r.AllRunningSec = time.Since(start).Seconds()
	var lat []time.Duration
	for _, d := range devs {
		if d.running > 0 {
			lat = append(lat, d.running)
		}
	}
	r.CreateToRunning = summarize(lat)
	if pending > 0 {
		r.Error = fmt.Sprintf("%d devices not running before timeout", pending)
		cleanup(c, label)
		return r
	}
	// Install the synthetic app on every device.
	t0 := time.Now()
	for _, d := range devs {
		if _, err := c.do("POST", "/devices/"+d.id+"/apps", map[string]any{"app_id": app}, nil); err != nil {
			r.APIErrors++
		}
	}
	for _, d := range devs {
		for time.Now().Before(deadline) {
			var apps struct {
				Items []struct {
					Status string `json:"status"`
				} `json:"items"`
			}
			_, _ = c.do("GET", "/devices/"+d.id+"/apps", nil, &apps)
			if len(apps.Items) > 0 && apps.Items[0].Status == "installed" {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	r.InstallAllSec = time.Since(t0).Seconds()
	// One run across all devices.
	var run struct {
		RunID string `json:"run_id"`
	}
	t1 := time.Now()
	if _, err := c.do("POST", "/runs", map[string]any{"workflow_id": wf, "concurrency": n, "target": map[string]any{"labels": map[string]string{"bench": label}},
		"inputs": map[string]any{"username": "bench"}}, &run); err != nil {
		r.Error = err.Error()
		cleanup(c, label)
		return r
	}
	for time.Now().Before(deadline) {
		var rd struct {
			Status  string `json:"status"`
			Devices []struct {
				Status     string     `json:"status"`
				StartedAt  *time.Time `json:"started_at"`
				FinishedAt *time.Time `json:"finished_at"`
			} `json:"devices"`
		}
		if _, err := c.do("GET", "/runs/"+run.RunID, nil, &rd); err != nil {
			r.APIErrors++
		}
		if rd.Status == "succeeded" || rd.Status == "failed" || rd.Status == "partial" || rd.Status == "cancelled" {
			r.RunWallSec = time.Since(t1).Seconds()
			var per []time.Duration
			for _, d := range rd.Devices {
				if d.Status == "succeeded" {
					r.RunSucceeded++
				} else {
					r.RunFailed++
				}
				if d.StartedAt != nil && d.FinishedAt != nil {
					per = append(per, d.FinishedAt.Sub(*d.StartedAt))
				}
			}
			r.RunDevice = summarize(per)
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if r.RunWallSec == 0 {
		r.Error = "workflow run did not finish before timeout"
	}
	t2 := time.Now()
	cleanup(c, label)
	r.TeardownSec = time.Since(t2).Seconds()
	return r
}

// cleanup stops and deletes every device of a step and waits until they are gone.
func cleanup(c *client, label string) {
	var page struct {
		Items []struct {
			ID    string `json:"id"`
			Name  string `json:"name"`
			State string `json:"state"`
		} `json:"items"`
	}
	for i := 0; i < 600; i++ {
		page.Items = nil
		_, _ = c.do("GET", "/devices?limit=200&label=bench="+label, nil, &page)
		if len(page.Items) == 0 {
			return
		}
		for _, d := range page.Items {
			switch d.State {
			case "running", "error":
				_, _ = c.do("POST", "/devices/"+d.ID+"/actions", map[string]any{"action": "stop"}, nil)
			case "stopped":
				_, _ = c.do("DELETE", "/devices/"+d.ID+"?confirm="+d.Name, nil, nil)
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func procStats(pid int) (rssKB int64, cpuSec float64) {
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid)); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(l, "VmRSS:") {
				f := strings.Fields(l)
				if len(f) >= 2 {
					rssKB, _ = strconv.ParseInt(f[1], 10, 64)
				}
			}
		}
	}
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil {
		s := string(b)
		if i := strings.LastIndexByte(s, ')'); i > 0 {
			f := strings.Fields(s[i+2:])
			if len(f) > 13 {
				u, _ := strconv.ParseFloat(f[11], 64)
				k, _ := strconv.ParseFloat(f[12], 64)
				cpuSec = (u + k) / 100 // USER_HZ is 100 on Linux
			}
		}
	}
	return
}

func host() hostInfo {
	h := hostInfo{CPUs: runtime.NumCPU(), GoOS: runtime.GOOS}
	if b, err := os.ReadFile("/proc/meminfo"); err == nil {
		h.MemTotal = strings.TrimSpace(strings.TrimPrefix(strings.Split(string(b), "\n")[0], "MemTotal:"))
	}
	if b, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		h.Kernel = strings.TrimSpace(string(b))
	}
	return h
}

func printTable(rep report) {
	fmt.Fprintf(os.Stderr, "\n%s\n", rep.Label)
	fmt.Fprintf(os.Stderr, "%-8s %-22s %-10s %-10s %-10s %-22s %-8s %-9s %-8s\n", "devices", "create→running p50/p95", "all_run_s", "install_s", "run_wall_s", "per-device run p50/p95", "ok/fail", "teardown", "cp_rss")
	for _, s := range rep.Steps {
		fmt.Fprintf(os.Stderr, "%-8d %-22s %-10.2f %-10.2f %-10.2f %-22s %-8s %-9.2f %-8s\n", s.Devices,
			fmt.Sprintf("%.0f/%.0f ms", s.CreateToRunning.P50, s.CreateToRunning.P95), s.AllRunningSec, s.InstallAllSec, s.RunWallSec,
			fmt.Sprintf("%.0f/%.0f ms", s.RunDevice.P50, s.RunDevice.P95), fmt.Sprintf("%d/%d", s.RunSucceeded, s.RunFailed), s.TeardownSec,
			fmt.Sprintf("%dMB", s.ControlPlaneRSS/1024))
		if s.Error != "" {
			fmt.Fprintf(os.Stderr, "   error: %s\n", s.Error)
		}
	}
}

func fatal(err error) {
	if errors.Is(err, io.EOF) {
		err = errors.New("unexpected EOF")
	}
	fmt.Fprintln(os.Stderr, "bench:", err)
	os.Exit(1)
}
