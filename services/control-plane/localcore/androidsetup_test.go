package localcore

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha1" //nolint:gosec
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeSDKRepo serves a tiny SDK repository: shell-script adb and emulator, and an image with system.img.
func fakeSDKRepo(t *testing.T) *httptest.Server {
	t.Helper()
	mk := func(files map[string]string) []byte {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for name, body := range files {
			h := &zip.FileHeader{Name: name, Method: zip.Deflate}
			h.SetMode(0o755)
			w, _ := zw.CreateHeader(h)
			_, _ = w.Write([]byte(body))
		}
		_ = zw.Close()
		return buf.Bytes()
	}
	abi := map[string]string{"arm64": "arm64-v8a", "amd64": "x86_64"}[runtime.GOARCH]
	files := map[string][]byte{
		"pt.zip":  mk(map[string]string{"platform-tools/adb": "#!/bin/sh\nexit 0\n"}),
		"em.zip":  mk(map[string]string{"emulator/emulator": "#!/bin/sh\n[ \"$1\" = -accel-check ] && printf 'accel:\\n0\\nfake hypervisor\\naccel\\n'\nexit 0\n"}),
		"img.zip": mk(map[string]string{abi + "/system.img": "img", abi + "/source.properties": "x"}),
	}
	arch := map[string]string{"arm64": "aarch64", "amd64": "x64"}[runtime.GOARCH]
	osName := map[string]string{"darwin": "macosx"}[runtime.GOOS]
	if osName == "" {
		osName = runtime.GOOS
	}
	archive := func(name string) string {
		h := sha1.Sum(files[name]) //nolint:gosec
		return fmt.Sprintf(`<archives><archive><complete><size>%d</size><checksum type="sha1">%s</checksum><url>%s</url></complete><host-os>%s</host-os><host-arch>%s</host-arch></archive></archives>`,
			len(files[name]), hex.EncodeToString(h[:]), name, osName, arch)
	}
	pkg := func(path, lic, name string) string {
		return `<remotePackage path="` + path + `"><revision><major>1</major></revision><display-name>` + path +
			`</display-name><uses-license ref="` + lic + `"/><channelRef ref="channel-0"/>` + archive(name) + `</remotePackage>`
	}
	repo := `<sdk:sdk-repository xmlns:sdk="x"><license id="sdk-lic" type="text">SDK licence text</license>` +
		pkg("platform-tools", "sdk-lic", "pt.zip") + pkg("emulator", "sdk-lic", "em.zip") + `</sdk:sdk-repository>`
	sys := `<sys-img:sdk-sys-img xmlns:sys-img="y"><license id="img-lic" type="text">Image licence text</license>` +
		pkg("system-images;android-35;google_apis_playstore;"+abi, "img-lic", "img.zip") + `</sys-img:sdk-sys-img>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch p := strings.TrimPrefix(r.URL.Path, "/"); p {
		case "repository2-3.xml":
			_, _ = io.WriteString(w, repo)
		case "sys-img/google_apis_playstore/sys-img2-3.xml":
			_, _ = io.WriteString(w, sys)
		default:
			b, ok := files[strings.TrimPrefix(p, "sys-img/google_apis_playstore/")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(b)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func avdCapability(h *harness) map[string]any {
	for _, w := range items(h.req(200, "GET", "/api/v1/workers", nil)) {
		caps, _ := w["capabilities"].([]any)
		for _, c := range caps {
			if m, _ := c.(map[string]any); m["engine"] == "avd" {
				return m
			}
		}
	}
	return nil
}

// TestDesktopCoreAndroidSetup: first-launch setup through the desktop UI routes. Nothing installs before the
// licences are accepted; after install the embedded worker reports the avd engine without a restart.
func TestDesktopCoreAndroidSetup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fakes")
	}
	repo := fakeSDKRepo(t)
	sdk := t.TempDir()
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	c, err := Start(ctx, Options{DataDir: dir, WebFS: webFS, MockBootDelay: 50 * time.Millisecond, Logs: io.Discard,
		AndroidSDKRoot: sdk, AndroidRepoURL: repo.URL})
	if err != nil {
		t.Fatalf("start core: %v", err)
	}
	h := &harness{t: t, c: c}
	defer func() { _ = c.Close() }()
	h.workerOnline()

	st := h.req(200, "GET", "/desktop/android-sdk", nil)
	if st["state"] != "needs_setup" || st["sdk_root"] != sdk {
		t.Fatalf("status before setup: %v", st)
	}
	lics, _ := st["licenses"].([]any)
	if len(lics) != 2 {
		t.Fatalf("licences: %v", st["licenses"])
	}
	var accepted []map[string]any
	for _, l := range lics {
		m := l.(map[string]any)
		if m["accepted"] != false || m["text"] == "" {
			t.Fatalf("licence: %v", m)
		}
		accepted = append(accepted, map[string]any{"id": m["id"], "sha256": m["sha256"]})
	}

	// Not accepted, partly accepted, or a different text: refused, nothing installed.
	for _, body := range []any{map[string]any{}, map[string]any{"accepted": accepted[:1]},
		map[string]any{"accepted": []map[string]any{{"id": accepted[0]["id"], "sha256": strings.Repeat("0", 64)}, accepted[1]}}} {
		if code, out := h.call("POST", "/desktop/android-sdk/install", body); code != 400 ||
			out["error"].(map[string]any)["code"] != "licence_not_accepted" {
			t.Fatalf("install without acceptance: %d %v", code, out)
		}
	}
	// A form post (no JSON content type) is refused.
	req := httptest.NewRequest("POST", "/desktop/android-sdk/install", strings.NewReader("accepted=all"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	c.UIHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("form post: %d", rec.Code)
	}
	if _, err := os.Stat(filepath.Join(sdk, "emulator")); !os.IsNotExist(err) {
		t.Fatal("installed before acceptance")
	}

	h.req(202, "POST", "/desktop/android-sdk/install", map[string]any{"accepted": accepted})
	eventually(t, 30*time.Second, "setup installed", func() bool {
		st = h.req(200, "GET", "/desktop/android-sdk", nil)
		if st["error"] != nil && st["error"] != "" {
			t.Fatalf("setup error: %v", st["error"])
		}
		return st["state"] == "installed"
	})
	if a, _ := st["accel"].(map[string]any); a == nil || a["ok"] != true || a["message"] != "fake hypervisor" {
		t.Fatalf("acceleration check after install: %v", st["accel"])
	}
	if b, err := os.ReadFile(filepath.Join(dir, "android-sdk-licences.json")); err != nil || !strings.Contains(string(b), "accepted_at") {
		t.Fatalf("acceptance record: %s %v", b, err)
	}
	// The worker re-probes at once: the avd engine no longer lacks tools or an image.
	eventually(t, 20*time.Second, "avd engine sees the SDK", func() bool {
		cp := avdCapability(h)
		if cp == nil {
			return false
		}
		reasons := fmt.Sprint(cp["reasons"])
		return !strings.Contains(reasons, "not found") && !strings.Contains(reasons, "no system image")
	})
	if code, _ := h.call("POST", "/desktop/android-sdk/install", map[string]any{"accepted": accepted}); code != 409 {
		t.Fatalf("second install: %d", code)
	}
	// The routes are not on the loopback WebSocket listener.
	resp, err := http.Get("http://" + c.WSAddr() + "/desktop/android-sdk")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("setup route on the network listener: %d", resp.StatusCode)
	}
}
