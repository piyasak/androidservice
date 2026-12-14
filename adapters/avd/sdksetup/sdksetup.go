// Package sdksetup installs the Android SDK packages the avd engine needs (platform-tools, emulator and one
// system image) without sdkmanager, Java or a terminal, so the desktop app can set itself up on first launch.
//
// Packages come only from Google's SDK repository over HTTPS (dl.google.com), stable channel only. Every
// archive is size-capped, checked against the SHA-1 the repository publishes and extracted with path and
// symlink checks. Nothing is installed until the owner has accepted each licence the packages require: the
// caller passes the SHA-256 of the exact licence text the owner was shown, so a changed text needs a new
// acceptance. Acceptances are recorded in DroidFleet's own file, not in the SDK's licenses folder.
package sdksetup

import (
	"archive/zip"
	"context"
	"crypto/sha1" //nolint:gosec // the SDK repository publishes SHA-1 checksums only; transport is HTTPS
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultBaseURL is Google's SDK repository.
const DefaultBaseURL = "https://dl.google.com/android/repository/"

const (
	maxManifest   = 16 << 20 // bytes
	maxArchive    = 4 << 30
	maxExtracted  = 16 << 30
	stableChannel = "channel-0"
	apiLevel      = "35" // Android 15: the image the desktop catalog offers (server.AVDImageSourceRef)
)

// Package is one SDK package to install.
type Package struct {
	Path     string `json:"path"` // sdkmanager id, e.g. "platform-tools"
	Display  string `json:"display"`
	Revision string `json:"revision"`
	License  string `json:"license"`
	URL      string `json:"-"`
	Size     int64  `json:"size"`
	SHA1     string `json:"-"`
	// Manifest is the package.xml written next to the installed package, as sdkmanager writes it. The
	// emulator reads it: without the system image's package.xml the guest's UI tree dump fails.
	Manifest []byte `json:"-"`
}

// License is a licence text the owner must accept before the packages that use it are installed.
type License struct {
	ID     string `json:"id"`
	Text   string `json:"text"`
	SHA256 string `json:"sha256"`
}

// Plan is what an install would download.
type Plan struct {
	Packages []Package `json:"packages"`
	Licenses []License `json:"licenses"`
	Bytes    int64     `json:"bytes"`
}

// Acceptance records that the owner accepted one licence text.
type Acceptance struct {
	ID         string    `json:"id"`
	SHA256     string    `json:"sha256"`
	AcceptedAt time.Time `json:"accepted_at"`
}

// Progress is reported while installing.
type Progress struct {
	Phase   string `json:"phase"` // download, verify, extract, done
	Package string `json:"package"`
	Done    int64  `json:"done"`  // bytes downloaded over the whole plan
	Total   int64  `json:"total"` // bytes to download over the whole plan
}

// Options configures the installer.
type Options struct {
	SDKRoot string
	BaseURL string // default DefaultBaseURL; tests point it at a local server
	Client  *http.Client
	GOOS    string
	GOARCH  string
}

func (o *Options) defaults() {
	if o.BaseURL == "" {
		o.BaseURL = DefaultBaseURL
	}
	if !strings.HasSuffix(o.BaseURL, "/") {
		o.BaseURL += "/"
	}
	if o.Client == nil {
		o.Client = &http.Client{Timeout: 0, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment,
			TLSHandshakeTimeout: 30 * time.Second, ResponseHeaderTimeout: 60 * time.Second}}
	}
	if o.GOOS == "" {
		o.GOOS = runtime.GOOS
	}
	if o.GOARCH == "" {
		o.GOARCH = runtime.GOARCH
	}
}

// ABI is the system image ABI for the host CPU ("" if unsupported).
func ABI(goarch string) string {
	switch goarch {
	case "arm64":
		return "arm64-v8a"
	case "amd64":
		return "x86_64"
	}
	return ""
}

// ImagePath is the system image package the installer provides for this host.
func ImagePath(goarch string) string {
	return "system-images;android-" + apiLevel + ";google_apis_playstore;" + ABI(goarch)
}

func exe(goos, name string) string {
	if goos == "windows" {
		return name + ".exe"
	}
	return name
}

// Missing lists the package ids not yet installed under sdkRoot, in install order.
func Missing(sdkRoot, goos, goarch string) []string {
	var out []string
	if !isFile(filepath.Join(sdkRoot, "platform-tools", exe(goos, "adb"))) {
		out = append(out, "platform-tools")
	}
	if !isFile(filepath.Join(sdkRoot, "emulator", exe(goos, "emulator"))) {
		out = append(out, "emulator")
	}
	img := ImagePath(goarch)
	if !isFile(filepath.Join(append([]string{sdkRoot}, append(strings.Split(img, ";"), "system.img")...)...)) {
		out = append(out, img)
	}
	return out
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

// --- repository manifest ---

type xmlRepo struct {
	Attrs    []xml.Attr `xml:",any,attr"`
	Licenses []struct {
		ID   string `xml:"id,attr"`
		Text string `xml:",chardata"`
	} `xml:"license"`
	Packages []struct {
		Inner    string `xml:",innerxml"`
		Path     string `xml:"path,attr"`
		Display  string `xml:"display-name"`
		Revision struct {
			Major string `xml:"major"`
			Minor string `xml:"minor"`
			Micro string `xml:"micro"`
		} `xml:"revision"`
		License struct {
			Ref string `xml:"ref,attr"`
		} `xml:"uses-license"`
		Channel struct {
			Ref string `xml:"ref,attr"`
		} `xml:"channelRef"`
		Archives []struct {
			Size     int64  `xml:"complete>size"`
			Checksum string `xml:"complete>checksum"`
			URL      string `xml:"complete>url"`
			HostOS   string `xml:"host-os"`
			HostArch string `xml:"host-arch"`
		} `xml:"archives>archive"`
	} `xml:"remotePackage"`
}

func (o *Options) fetch(ctx context.Context, rel string, limit int64) ([]byte, error) {
	u, err := o.resolve(rel)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := o.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", rel, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: HTTP %d", rel, resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", rel, err)
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("download %s: larger than %d bytes", rel, limit)
	}
	return b, nil
}

// resolve joins a repository-relative name onto BaseURL and refuses anything that leaves it.
func (o *Options) resolve(rel string) (string, error) {
	base, err := url.Parse(o.BaseURL)
	if err != nil {
		return "", err
	}
	r, err := url.Parse(rel)
	if err != nil || r.IsAbs() || r.Host != "" || strings.HasPrefix(rel, "/") || strings.Contains(rel, "..") || strings.Contains(rel, "\\") {
		return "", fmt.Errorf("refusing archive url %q", rel)
	}
	u := base.ResolveReference(r)
	if u.Host != base.Host || u.Scheme != base.Scheme || !strings.HasPrefix(u.Path, base.Path) {
		return "", fmt.Errorf("refusing archive url %q", rel)
	}
	return u.String(), nil
}

func hostOS(goos string) string {
	if goos == "darwin" {
		return "macosx"
	}
	return goos
}

func hostArch(goarch string) string {
	switch goarch {
	case "arm64":
		return "aarch64"
	case "amd64":
		return "x64"
	}
	return goarch
}

func revision(major, minor, micro string) (string, [3]int) {
	var n [3]int
	parts := []string{}
	for i, s := range []string{major, minor, micro} {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		n[i], _ = strconv.Atoi(s)
		parts = append(parts, s)
	}
	return strings.Join(parts, "."), n
}

func newer(a, b [3]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

// pick returns the newest stable package with path id and an archive for this host.
func pick(r *xmlRepo, id, base string, goos, goarch string) (Package, bool) {
	var best Package
	var bestRev [3]int
	found := false
	for _, p := range r.Packages {
		if p.Path != id || p.Channel.Ref != stableChannel {
			continue
		}
		rev, n := revision(p.Revision.Major, p.Revision.Minor, p.Revision.Micro)
		for _, a := range p.Archives {
			if a.HostOS != "" && a.HostOS != hostOS(goos) {
				continue
			}
			if a.HostArch != "" && a.HostArch != hostArch(goarch) {
				continue
			}
			if found && !newer(n, bestRev) {
				continue
			}
			best = Package{Path: id, Display: strings.TrimSpace(p.Display), Revision: rev, License: p.License.Ref,
				URL: base + strings.TrimSpace(a.URL), Size: a.Size, SHA1: strings.ToLower(strings.TrimSpace(a.Checksum)),
				Manifest: []byte(p.Inner)}
			bestRev, found = n, true
		}
	}
	return best, found
}

// FetchPlan reads the repository and returns what must be downloaded for the packages still missing.
// It returns an empty plan when nothing is missing.
func FetchPlan(ctx context.Context, o Options) (Plan, error) {
	o.defaults()
	missing := Missing(o.SDKRoot, o.GOOS, o.GOARCH)
	if len(missing) == 0 {
		return Plan{}, nil
	}
	if ABI(o.GOARCH) == "" {
		return Plan{}, fmt.Errorf("no Android system image for CPU %s", o.GOARCH)
	}
	type source struct {
		manifest, base string
		repo           *xmlRepo
	}
	sources := []*source{{manifest: "repository2-3.xml"}, {manifest: "sys-img/google_apis_playstore/sys-img2-3.xml", base: "sys-img/google_apis_playstore/"}}
	licenses := map[string]string{}
	for _, s := range sources {
		b, err := o.fetch(ctx, s.manifest, maxManifest)
		if err != nil {
			return Plan{}, err
		}
		s.repo = &xmlRepo{}
		if err := xml.Unmarshal(b, s.repo); err != nil {
			return Plan{}, fmt.Errorf("read %s: %w", s.manifest, err)
		}
		for _, l := range s.repo.Licenses {
			if _, ok := licenses[l.ID]; !ok {
				licenses[l.ID] = l.Text
			}
		}
	}
	var plan Plan
	need := map[string]bool{}
	for _, id := range missing {
		var p Package
		ok := false
		for _, s := range sources {
			if p, ok = pick(s.repo, id, s.base, o.GOOS, o.GOARCH); ok {
				p.Manifest = localManifest(s.repo.Attrs, p, licenses[p.License])
				break
			}
		}
		if !ok {
			return Plan{}, fmt.Errorf("package %s is not offered for %s/%s", id, o.GOOS, o.GOARCH)
		}
		if p.Size <= 0 || p.Size > maxArchive || len(p.SHA1) != 40 {
			return Plan{}, fmt.Errorf("package %s: unusable archive entry", id)
		}
		if _, ok := licenses[p.License]; !ok {
			return Plan{}, fmt.Errorf("package %s: licence %q missing from repository", id, p.License)
		}
		plan.Packages = append(plan.Packages, p)
		plan.Bytes += p.Size
		need[p.License] = true
	}
	ids := make([]string, 0, len(need))
	for id := range need {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		plan.Licenses = append(plan.Licenses, License{ID: id, Text: licenses[id], SHA256: TextHash(licenses[id])})
	}
	return plan, nil
}

var (
	reChannel  = regexp.MustCompile(`(?s)\s*<channelRef\b[^>]*/>`)
	reArchives = regexp.MustCompile(`(?s)\s*<archives>.*?</archives>`)
	reABI      = regexp.MustCompile(`([ \t]*)(<abi>([a-z0-9_-]+)</abi>)`)
	xmlText    = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
)

// localManifest builds the package.xml sdkmanager would write: the repository entry without its channel and
// archives, as a localPackage, with the licence text and the manifest's namespace prefixes.
func localManifest(rootAttrs []xml.Attr, p Package, licence string) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n")
	b.WriteString(`<ns2:repository xmlns:ns2="http://schemas.android.com/repository/android/common/02"`)
	for _, a := range rootAttrs {
		if a.Name.Space == "xmlns" && a.Name.Local != "ns2" {
			b.WriteString(" xmlns:" + a.Name.Local + `="` + xmlText.Replace(a.Value) + `"`)
		}
	}
	b.WriteString(">\n    <license id=\"" + xmlText.Replace(p.License) + `" type="text">` + xmlText.Replace(licence) + "</license>\n")
	b.WriteString(`    <localPackage path="` + xmlText.Replace(p.Path) + `" obsolete="false">`)
	inner := reArchives.ReplaceAllString(reChannel.ReplaceAllString(string(p.Manifest), ""), "")
	if !strings.Contains(inner, "<abis>") {
		// sdkmanager adds the ABI list on its own line. The emulator reads this file line by line: with <abis>
		// on the <abi> line the guest's UI tree dump fails (measured on emulator 37.3.10).
		inner = reABI.ReplaceAllString(inner, "$1$2\n$1<abis>$3</abis>")
	}
	b.WriteString(inner)
	b.WriteString("</localPackage>\n</ns2:repository>\n")
	return []byte(b.String())
}

// TextHash is the SHA-256 of a licence text, hex encoded.
func TextHash(text string) string {
	h := sha256.Sum256([]byte(text))
	return hex.EncodeToString(h[:])
}

// --- acceptance record ---

var recMu sync.Mutex

// Accepted reads the acceptances recorded in file (missing file: none).
func Accepted(file string) ([]Acceptance, error) {
	recMu.Lock()
	defer recMu.Unlock()
	return readAccepted(file)
}

func readAccepted(file string) ([]Acceptance, error) {
	b, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Acceptance
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("read %s: %w", file, err)
	}
	return out, nil
}

// Record adds acceptances to file.
func Record(file string, acc ...Acceptance) error {
	recMu.Lock()
	defer recMu.Unlock()
	cur, err := readAccepted(file)
	if err != nil {
		return err
	}
	cur = append(cur, acc...)
	b, _ := json.MarshalIndent(cur, "", "  ")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, file)
}

// Unaccepted returns the plan's licences that have no matching acceptance.
func Unaccepted(plan Plan, acc []Acceptance) []License {
	ok := map[string]bool{}
	for _, a := range acc {
		ok[a.ID+"\x00"+a.SHA256] = true
	}
	var out []License
	for _, l := range plan.Licenses {
		if !ok[l.ID+"\x00"+l.SHA256] {
			out = append(out, l)
		}
	}
	return out
}

// --- install ---

// ErrNotAccepted is returned when a licence of the plan has not been accepted.
var ErrNotAccepted = errors.New("licence not accepted")

// Install downloads, verifies and extracts every package of plan into SDKRoot. Each licence of the plan must
// have a matching acceptance in acc. A package is moved into place only after it is fully extracted, so an
// interrupted install leaves no half-installed package behind.
func Install(ctx context.Context, o Options, plan Plan, acc []Acceptance, progress func(Progress)) error {
	o.defaults()
	if progress == nil {
		progress = func(Progress) {}
	}
	if un := Unaccepted(plan, acc); len(un) > 0 {
		return fmt.Errorf("%w: %s", ErrNotAccepted, un[0].ID)
	}
	if o.SDKRoot == "" {
		return errors.New("no SDK folder")
	}
	work := filepath.Join(o.SDKRoot, ".droidfleet-setup")
	if err := os.MkdirAll(work, 0o755); err != nil {
		return err
	}
	defer os.RemoveAll(work)
	var done int64
	for _, p := range plan.Packages {
		zipPath := filepath.Join(work, "pkg.zip")
		if err := o.download(ctx, p, zipPath, func(n int64) {
			progress(Progress{Phase: "download", Package: p.Path, Done: done + n, Total: plan.Bytes})
		}); err != nil {
			return err
		}
		done += p.Size
		progress(Progress{Phase: "extract", Package: p.Path, Done: done, Total: plan.Bytes})
		stage := filepath.Join(work, "stage")
		_ = os.RemoveAll(stage)
		if err := extract(ctx, zipPath, stage); err != nil {
			return fmt.Errorf("%s: %w", p.Path, err)
		}
		_ = os.Remove(zipPath)
		if len(p.Manifest) > 0 {
			if err := writeManifest(stage, p.Manifest); err != nil {
				return fmt.Errorf("%s: %w", p.Path, err)
			}
		}
		if err := place(stage, filepath.Join(append([]string{o.SDKRoot}, strings.Split(p.Path, ";")...)...)); err != nil {
			return fmt.Errorf("%s: %w", p.Path, err)
		}
	}
	progress(Progress{Phase: "done", Done: done, Total: plan.Bytes})
	return nil
}

func (o *Options) download(ctx context.Context, p Package, dst string, onBytes func(int64)) error {
	u, err := o.resolve(p.URL)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	resp, err := o.Client.Do(req)
	if err != nil {
		return fmt.Errorf("download %s: %w", p.Path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: HTTP %d", p.Path, resp.StatusCode)
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha1.New() //nolint:gosec
	var n int64
	buf := make([]byte, 1<<20)
	last := time.Time{}
	for {
		k, rerr := resp.Body.Read(buf)
		if k > 0 {
			n += int64(k)
			if n > p.Size {
				return fmt.Errorf("download %s: larger than the %d bytes the repository lists", p.Path, p.Size)
			}
			if _, err := f.Write(buf[:k]); err != nil {
				return err
			}
			h.Write(buf[:k])
			if time.Since(last) > 200*time.Millisecond {
				onBytes(n)
				last = time.Now()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return fmt.Errorf("download %s: %w", p.Path, rerr)
		}
	}
	onBytes(n)
	if n != p.Size {
		return fmt.Errorf("download %s: got %d of %d bytes", p.Path, n, p.Size)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != p.SHA1 {
		return fmt.Errorf("download %s: checksum mismatch", p.Path)
	}
	return f.Close()
}

// extract unpacks a zip into dst, refusing absolute or escaping names and symlinks that point outside dst.
func extract(ctx context.Context, zipPath, dst string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	realDst, err := filepath.EvalSymlinks(dst)
	if err != nil {
		return err
	}
	var total uint64
	for _, f := range zr.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := f.Name
		if strings.Contains(name, "\\") || path.IsAbs(name) || name != path.Clean(name) && name != path.Clean(name)+"/" {
			return fmt.Errorf("refusing archive entry %q", name)
		}
		clean := path.Clean(name)
		if clean == ".." || strings.HasPrefix(clean, "../") {
			return fmt.Errorf("refusing archive entry %q", name)
		}
		target := filepath.Join(dst, filepath.FromSlash(clean))
		mode := f.Mode()
		switch {
		case mode.IsDir():
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			if err := within(realDst, target); err != nil {
				return err
			}
			continue
		case mode&os.ModeSymlink != 0:
			if err := writeLink(f, realDst, target); err != nil {
				return err
			}
			continue
		case !mode.IsRegular():
			return fmt.Errorf("refusing archive entry %q (%s)", name, mode.Type())
		}
		total += f.UncompressedSize64
		if total > maxExtracted {
			return errors.New("archive expands beyond the size limit")
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := within(realDst, filepath.Dir(target)); err != nil {
			return err
		}
		if err := writeFile(f, target, mode.Perm()|0o600); err != nil {
			return err
		}
	}
	return nil
}

func writeFile(f *zip.File, target string, perm os.FileMode) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm&0o755)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, io.LimitReader(rc, int64(f.UncompressedSize64)+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if uint64(n) != f.UncompressedSize64 {
		return fmt.Errorf("archive entry %q has the wrong size", f.Name)
	}
	return nil
}

// within fails unless p, with every symlink resolved, is realDst or inside it. Checking the real path (not
// just the entry name) stops an archive from escaping through a symlink it created earlier.
func within(realDst, p string) error {
	rp, err := filepath.EvalSymlinks(p)
	if err != nil {
		return err
	}
	if rp != realDst && !strings.HasPrefix(rp, realDst+string(filepath.Separator)) {
		return fmt.Errorf("refusing archive entry outside the install folder: %s", p)
	}
	return nil
}

// writeLink creates a relative symlink whose target, resolved from its real parent folder, stays in realDst.
func writeLink(f *zip.File, realDst, target string) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	b, err := io.ReadAll(io.LimitReader(rc, 4097))
	rc.Close()
	if err != nil {
		return err
	}
	link := string(b)
	if len(b) > 4096 || link == "" || filepath.IsAbs(link) || strings.Contains(link, "\\") || strings.ContainsRune(link, 0) {
		return fmt.Errorf("refusing symlink %q -> %q", f.Name, link)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(target))
	if err != nil {
		return err
	}
	if err := within(realDst, parent); err != nil {
		return err
	}
	res := filepath.Clean(filepath.Join(parent, filepath.FromSlash(link)))
	if res != realDst && !strings.HasPrefix(res, realDst+string(filepath.Separator)) {
		return fmt.Errorf("refusing symlink %q -> %q", f.Name, link)
	}
	return os.Symlink(link, target)
}

// writeManifest writes package.xml into the single top-level folder of stage, before it is moved into place.
func writeManifest(stage string, manifest []byte) error {
	ents, err := os.ReadDir(stage)
	if err != nil {
		return err
	}
	if len(ents) != 1 || !ents[0].IsDir() {
		return errors.New("unexpected archive layout")
	}
	return os.WriteFile(filepath.Join(stage, ents[0].Name(), "package.xml"), manifest, 0o644)
}

// place moves the single top-level folder of stage (the layout of every SDK archive) to final.
func place(stage, final string) error {
	ents, err := os.ReadDir(stage)
	if err != nil {
		return err
	}
	if len(ents) != 1 || !ents[0].IsDir() {
		return errors.New("unexpected archive layout")
	}
	if err := os.MkdirAll(filepath.Dir(final), 0o755); err != nil {
		return err
	}
	if _, err := os.Lstat(final); err == nil {
		old := final + ".droidfleet-old"
		_ = os.RemoveAll(old)
		if err := os.Rename(final, old); err != nil {
			return err
		}
		defer os.RemoveAll(old)
	}
	return os.Rename(filepath.Join(stage, ents[0].Name()), final)
}
