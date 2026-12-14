package sdksetup

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha1" //nolint:gosec
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type entry struct {
	name, body string
	mode       os.FileMode
}

func mkzip(t *testing.T, es ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range es {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		m := e.mode
		if m == 0 {
			m = 0o644
		}
		h.SetMode(m)
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(e.body))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sum(b []byte) string { h := sha1.Sum(b); return hex.EncodeToString(h[:]) } //nolint:gosec

type fakeRepo struct {
	files map[string][]byte
	repo  string
	sys   string
}

func (f *fakeRepo) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch p := strings.TrimPrefix(r.URL.Path, "/repo/"); p {
	case "repository2-3.xml":
		_, _ = w.Write([]byte(f.repo))
	case "sys-img/google_apis_playstore/sys-img2-3.xml":
		_, _ = w.Write([]byte(f.sys))
	default:
		b, ok := f.files[p]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
	}
}

func pkgXML(path, channel, lic, major string, archives ...string) string {
	return fmt.Sprintf(`<remotePackage path=%q><revision><major>%s</major><minor>0</minor></revision><display-name>%s</display-name>
<uses-license ref=%q/><channelRef ref=%q/><archives>%s</archives></remotePackage>`, path, major, path, lic, channel, strings.Join(archives, ""))
}

func archiveXML(url string, b []byte, osName, arch string) string {
	s := fmt.Sprintf(`<archive><complete><size>%d</size><checksum type="sha1">%s</checksum><url>%s</url></complete>`, len(b), sum(b), url)
	if osName != "" {
		s += "<host-os>" + osName + "</host-os>"
	}
	if arch != "" {
		s += "<host-arch>" + arch + "</host-arch>"
	}
	return s + "</archive>"
}

const sdkLicense = "Terms and Conditions\n\nThe SDK licence text.\n"
const armLicense = "ARM image licence text.\n"

// newRepo builds a repository with stable and dev packages for macOS arm64 and other hosts.
func newRepo(t *testing.T) (*fakeRepo, *httptest.Server) {
	t.Helper()
	pt := mkzip(t, entry{name: "platform-tools/"}, entry{name: "platform-tools/adb", body: "#!/bin/sh\n", mode: 0o755})
	ptDev := mkzip(t, entry{name: "platform-tools/adb", body: "dev", mode: 0o755})
	em := mkzip(t, entry{name: "emulator/emulator", body: "#!/bin/sh\n", mode: 0o755},
		entry{name: "emulator/lib/libx.1.dylib", body: "lib"},
		entry{name: "emulator/lib/libx.dylib", body: "libx.1.dylib", mode: os.ModeSymlink | 0o777})
	emOld := mkzip(t, entry{name: "emulator/emulator", body: "old", mode: 0o755})
	emX64 := mkzip(t, entry{name: "emulator/emulator", body: "x64", mode: 0o755})
	img := mkzip(t, entry{name: "arm64-v8a/system.img", body: "img"}, entry{name: "arm64-v8a/source.properties", body: "x"})
	f := &fakeRepo{files: map[string][]byte{"pt.zip": pt, "pt-dev.zip": ptDev, "em.zip": em, "em-old.zip": emOld,
		"em-x64.zip": emX64, "sys-img/google_apis_playstore/img.zip": img}}
	f.repo = `<?xml version="1.0"?><sdk-repository>
<license id="android-sdk-license" type="text">` + sdkLicense + `</license>
<license id="android-sdk-preview-license" type="text">preview</license>` +
		pkgXML("platform-tools", "channel-0", "android-sdk-license", "37", archiveXML("pt.zip", pt, "macosx", ""), archiveXML("nope.zip", pt, "linux", "")) +
		pkgXML("platform-tools", "channel-2", "android-sdk-preview-license", "99", archiveXML("pt-dev.zip", ptDev, "macosx", "")) +
		pkgXML("emulator", "channel-0", "android-sdk-license", "36", archiveXML("em-old.zip", emOld, "macosx", "aarch64")) +
		pkgXML("emulator", "channel-0", "android-sdk-license", "37", archiveXML("em.zip", em, "macosx", "aarch64"), archiveXML("em-x64.zip", emX64, "macosx", "x64")) +
		`</sdk-repository>`
	f.sys = `<?xml version="1.0"?><sys-img>
<license id="android-sdk-arm-dbt-license" type="text">` + armLicense + `</license>` +
		pkgXML("system-images;android-35;google_apis_playstore;arm64-v8a", "channel-0", "android-sdk-arm-dbt-license", "9", archiveXML("img.zip", img, "", "")) +
		`</sys-img>`
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv
}

func opts(srv *httptest.Server, sdk string) Options {
	return Options{SDKRoot: sdk, BaseURL: srv.URL + "/repo/", Client: srv.Client(), GOOS: "darwin", GOARCH: "arm64"}
}

func acceptAll(p Plan) []Acceptance {
	var a []Acceptance
	for _, l := range p.Licenses {
		a = append(a, Acceptance{ID: l.ID, SHA256: l.SHA256})
	}
	return a
}

func TestPlanPicksNewestStableForHost(t *testing.T) {
	_, srv := newRepo(t)
	sdk := t.TempDir()
	p, err := FetchPlan(context.Background(), opts(srv, sdk))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, pk := range p.Packages {
		got = append(got, pk.Path+"@"+pk.Revision+"="+pk.URL)
	}
	want := []string{"platform-tools@37.0=pt.zip", "emulator@37.0=em.zip",
		"system-images;android-35;google_apis_playstore;arm64-v8a@9.0=sys-img/google_apis_playstore/img.zip"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("plan:\n got %v\nwant %v", got, want)
	}
	if len(p.Licenses) != 2 || p.Licenses[0].ID != "android-sdk-arm-dbt-license" || p.Licenses[1].Text != sdkLicense ||
		p.Licenses[1].SHA256 != TextHash(sdkLicense) {
		t.Fatalf("licences: %+v", p.Licenses)
	}
}

func TestInstallNeedsAcceptanceThenInstalls(t *testing.T) {
	_, srv := newRepo(t)
	sdk := t.TempDir()
	o := opts(srv, sdk)
	p, err := FetchPlan(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if err := Install(context.Background(), o, p, nil, nil); !errors.Is(err, ErrNotAccepted) {
		t.Fatalf("no acceptance: %v", err)
	}
	stale := acceptAll(p)
	stale[0].SHA256 = TextHash("an older text")
	if err := Install(context.Background(), o, p, stale, nil); !errors.Is(err, ErrNotAccepted) {
		t.Fatalf("stale acceptance: %v", err)
	}
	if len(Missing(sdk, "darwin", "arm64")) != 3 {
		t.Fatal("nothing may be installed before acceptance")
	}
	var last Progress
	if err := Install(context.Background(), o, p, acceptAll(p), func(pr Progress) { last = pr }); err != nil {
		t.Fatal(err)
	}
	if m := Missing(sdk, "darwin", "arm64"); len(m) != 0 {
		t.Fatalf("still missing %v", m)
	}
	if last.Phase != "done" || last.Done != p.Bytes || last.Total != p.Bytes {
		t.Fatalf("progress %+v (bytes %d)", last, p.Bytes)
	}
	if st, _ := os.Stat(filepath.Join(sdk, "emulator", "emulator")); runtime.GOOS != "windows" && st.Mode().Perm()&0o100 == 0 {
		t.Fatalf("emulator not executable: %v", st.Mode())
	}
	if l, err := os.Readlink(filepath.Join(sdk, "emulator", "lib", "libx.dylib")); err != nil || l != "libx.1.dylib" {
		t.Fatalf("symlink: %q %v", l, err)
	}
	px, err := os.ReadFile(filepath.Join(sdk, "system-images", "android-35", "google_apis_playstore", "arm64-v8a", "package.xml"))
	if err != nil {
		t.Fatal(err)
	}
	var local struct {
		License struct {
			ID   string `xml:"id,attr"`
			Text string `xml:",chardata"`
		} `xml:"license"`
		Pkg struct {
			Path  string `xml:"path,attr"`
			Inner string `xml:",innerxml"`
		} `xml:"localPackage"`
	}
	if err := xml.Unmarshal(px, &local); err != nil {
		t.Fatalf("package.xml: %v\n%s", err, px)
	}
	if local.Pkg.Path != "system-images;android-35;google_apis_playstore;arm64-v8a" || local.License.ID != "android-sdk-arm-dbt-license" ||
		local.License.Text != armLicense || !strings.Contains(local.Pkg.Inner, "<display-name>") ||
		strings.Contains(local.Pkg.Inner, "archive") || strings.Contains(local.Pkg.Inner, "channelRef") {
		t.Fatalf("package.xml content:\n%s", px)
	}
	if _, err := os.Stat(filepath.Join(sdk, ".droidfleet-setup")); !os.IsNotExist(err) {
		t.Fatal("work folder left behind")
	}
	if p2, err := FetchPlan(context.Background(), o); err != nil || len(p2.Packages) != 0 {
		t.Fatalf("second plan: %+v %v", p2, err)
	}
}

func TestInstallRefusesBadDownloads(t *testing.T) {
	f, srv := newRepo(t)
	sdk := t.TempDir()
	o := opts(srv, sdk)
	p, err := FetchPlan(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	f.files["pt.zip"] = append([]byte{}, f.files["pt-dev.zip"]...) // different bytes than listed
	if err := Install(context.Background(), o, p, acceptAll(p), nil); err == nil || !strings.Contains(err.Error(), "bytes") && !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("tampered archive: %v", err)
	}
	if _, err := os.Stat(filepath.Join(sdk, "platform-tools")); !os.IsNotExist(err) {
		t.Fatal("tampered package was installed")
	}
}

func TestPlanRefusesArchiveOutsideRepository(t *testing.T) {
	for _, url := range []string{"../evil.zip", "https://evil.example/x.zip", "//evil.example/x.zip", "/abs.zip", "a\\b.zip"} {
		f, srv := newRepo(t)
		b := f.files["pt.zip"]
		f.repo = `<sdk-repository><license id="android-sdk-license" type="text">x</license>` +
			pkgXML("platform-tools", "channel-0", "android-sdk-license", "1", archiveXML(url, b, "macosx", "")) + `</sdk-repository>`
		o := opts(srv, t.TempDir())
		p, err := FetchPlan(context.Background(), o)
		if err != nil {
			continue // refused while planning is fine too
		}
		if err := Install(context.Background(), o, p, acceptAll(p), nil); err == nil || !strings.Contains(err.Error(), "refusing") {
			t.Fatalf("%s: %v", url, err)
		}
	}
}

func TestExtractRefusesEscapes(t *testing.T) {
	cases := map[string][]entry{
		"dotdot":        {{name: "pkg/../../evil", body: "x"}},
		"absolute":      {{name: "/etc/evil", body: "x"}},
		"abs link":      {{name: "pkg/l", body: "/etc", mode: os.ModeSymlink | 0o777}},
		"up link":       {{name: "pkg/l", body: "../../etc", mode: os.ModeSymlink | 0o777}},
		"through link":  {{name: "pkg/a", body: ".", mode: os.ModeSymlink | 0o777}, {name: "pkg/a/a/a/b", body: "../../../..", mode: os.ModeSymlink | 0o777}},
		"file via link": {{name: "pkg/up", body: "..", mode: os.ModeSymlink | 0o777}, {name: "pkg/up/up2", body: "..", mode: os.ModeSymlink | 0o777}, {name: "pkg/up/up2/evil", body: "x"}},
	}
	for name, es := range cases {
		dir := t.TempDir()
		z := filepath.Join(dir, "a.zip")
		if err := os.WriteFile(z, mkzip(t, es...), 0o600); err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(dir, "out")
		if err := extract(context.Background(), z, dst); err == nil {
			t.Errorf("%s: extracted", name)
		}
		if _, err := os.Lstat(filepath.Join(dir, "evil")); err == nil {
			t.Errorf("%s: wrote outside", name)
		}
	}
}

func TestMissingAndRecord(t *testing.T) {
	sdk := t.TempDir()
	if got := Missing(sdk, "darwin", "arm64"); len(got) != 3 || got[2] != ImagePath("arm64") {
		t.Fatalf("missing %v", got)
	}
	file := filepath.Join(t.TempDir(), "acc.json")
	if a, err := Accepted(file); err != nil || len(a) != 0 {
		t.Fatalf("empty: %v %v", a, err)
	}
	if err := Record(file, Acceptance{ID: "x", SHA256: "y"}); err != nil {
		t.Fatal(err)
	}
	a, err := Accepted(file)
	if err != nil || len(a) != 1 || a[0].ID != "x" {
		t.Fatalf("recorded: %v %v", a, err)
	}
	if st, _ := os.Stat(file); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
}

// TestLocalManifestLayout: the emulator reads package.xml line by line, so <abis> must sit on its own line
// (with it on the <abi> line the guest's UI tree dump failed on a real emulator).
func TestLocalManifestLayout(t *testing.T) {
	inner := "\n    <type-details xsi:type=\"sys-img:sysImgDetailsType\">\n      <abi>arm64-v8a</abi>\n    </type-details>\n" +
		"    <channelRef ref=\"channel-0\"/>\n    <archives><archive><complete><url>x.zip</url></complete></archive></archives>\n"
	m := string(localManifest([]xml.Attr{{Name: xml.Name{Space: "xmlns", Local: "sys-img"}, Value: "http://example/sys-img2/03"}},
		Package{Path: "system-images;android-35;google_apis_playstore;arm64-v8a", License: "lic", Manifest: []byte(inner)}, "line 1\n\"line\" <2>\n"))
	for _, want := range []string{"\n      <abi>arm64-v8a</abi>\n      <abis>arm64-v8a</abis>\n", `xmlns:sys-img="http://example/sys-img2/03"`,
		"type=\"text\">line 1\n&quot;line&quot; &lt;2&gt;\n</license>", `<localPackage path="system-images;android-35;google_apis_playstore;arm64-v8a" obsolete="false">`} {
		if !strings.Contains(m, want) {
			t.Fatalf("missing %q in\n%s", want, m)
		}
	}
	if strings.Contains(m, "archive") || strings.Contains(m, "channelRef") {
		t.Fatalf("download details left in\n%s", m)
	}
	if err := xml.Unmarshal([]byte(m), new(struct{})); err != nil {
		t.Fatalf("not XML: %v", err)
	}
}
