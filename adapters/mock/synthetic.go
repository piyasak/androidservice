package mock

import (
	"fmt"
	"strings"

	"github.com/piyasak/androidservice/adapters"
)

// SyntheticPackage is the built-in synthetic test app used for end-to-end demos (PRD §7).
const SyntheticPackage = "com.droidfleet.synthetic"

// SyntheticSHA256 identifies the synthetic app "APK" for the mock engine: sha256 of SyntheticAPK.
var SyntheticAPK = []byte("DroidFleet synthetic test app (mock engine only) v1.0.0\n")

// LauncherPackage is the mock home screen.
const LauncherPackage = "com.droidfleet.launcher"

// appState holds per-app UI state.
type appState struct {
	Screen   string `json:"screen"` // login, home
	Username string `json:"username"`
	// PasswordLen only: the mock never stores password text.
	PasswordLen int    `json:"password_len"`
	Error       string `json:"error"`
	Counter     int    `json:"counter"`
	Dark        bool   `json:"dark"`
	Focus       string `json:"focus"`
}

const logicalW, logicalH = 360, 640

func n(id, text, class string, l, t, r, b int, click, pw bool) adapters.UINode {
	return adapters.UINode{ResourceID: id, Text: text, Class: class, Bounds: [4]int{l, t, r, b}, Clickable: click, Password: pw, Enabled: true}
}

// tree builds the logical (360x640) UI tree for the device's foreground app.
func (d *device) tree() adapters.UINode {
	root := adapters.UINode{Class: "android.widget.FrameLayout", Bounds: [4]int{0, 0, logicalW, logicalH}, Enabled: true}
	switch d.Foreground {
	case SyntheticPackage:
		st := d.Apps[SyntheticPackage]
		id := func(s string) string { return SyntheticPackage + ":id/" + s }
		if st == nil || st.Screen == "login" {
			if st == nil {
				st = &appState{Screen: "login"}
			}
			root.Children = []adapters.UINode{
				n(id("title"), "Synthetic Test App", "android.widget.TextView", 20, 40, 340, 80, false, false),
				n(id("username"), st.Username, "android.widget.EditText", 20, 140, 340, 190, true, false),
				n(id("password"), strings.Repeat("*", st.PasswordLen), "android.widget.EditText", 20, 210, 340, 260, true, true),
				n(id("login"), "Sign in", "android.widget.Button", 20, 290, 340, 340, true, false),
			}
			root.Children[1].ContentDesc = "Username"
			root.Children[2].ContentDesc = "Password"
			if st.Error != "" {
				root.Children = append(root.Children, n(id("error"), st.Error, "android.widget.TextView", 20, 360, 340, 390, false, false))
			}
		} else {
			mode := "Light"
			if st.Dark {
				mode = "Dark"
			}
			root.Children = []adapters.UINode{
				n(id("welcome"), "Welcome, "+st.Username, "android.widget.TextView", 20, 40, 340, 80, false, false),
				n(id("counter"), fmt.Sprintf("Items: %d", st.Counter), "android.widget.TextView", 20, 120, 340, 160, false, false),
				n(id("add"), "Add item", "android.widget.Button", 20, 180, 170, 230, true, false),
				n(id("reset"), "Reset", "android.widget.Button", 190, 180, 340, 230, true, false),
				n(id("toggle_dark"), "Theme: "+mode, "android.widget.Switch", 20, 260, 340, 310, true, false),
				n(id("logout"), "Sign out", "android.widget.Button", 20, 560, 340, 610, true, false),
			}
		}
	default:
		root.Children = []adapters.UINode{n("launcher:title", "Home", "android.widget.TextView", 20, 30, 340, 70, false, false)}
		i := 0
		for _, pkg := range d.sortedApps() {
			if pkg == LauncherPackage {
				continue
			}
			top := 100 + i*70
			label := pkg
			if pkg == SyntheticPackage {
				label = "Synthetic Test App"
			}
			node := n("launcher:"+pkg, label, "android.widget.Button", 20, top, 340, top+56, true, false)
			node.ContentDesc = pkg
			root.Children = append(root.Children, node)
			i++
		}
	}
	return root
}

// tap handles a tap at logical coordinates. It returns the node that was hit (if any).
func (d *device) tap(x, y int) *adapters.UINode {
	tree := d.tree()
	var hit *adapters.UINode
	for _, c := range tree.Children {
		c := c
		if c.Clickable && c.Contains(x, y) {
			hit = &c
		}
	}
	if hit == nil {
		return nil
	}
	if d.Foreground != SyntheticPackage {
		if strings.HasPrefix(hit.ResourceID, "launcher:") {
			d.Foreground = strings.TrimPrefix(hit.ResourceID, "launcher:")
			d.ensureApp(d.Foreground)
		}
		return hit
	}
	st := d.ensureApp(SyntheticPackage)
	switch strings.TrimPrefix(hit.ResourceID, SyntheticPackage+":id/") {
	case "username":
		st.Focus = "username"
	case "password":
		st.Focus = "password"
	case "login":
		if st.Username != "" && st.PasswordLen >= 4 {
			st.Screen, st.Error, st.Focus = "home", "", ""
		} else {
			st.Error = "Invalid credentials"
		}
		st.PasswordLen = 0
	case "add":
		st.Counter++
	case "reset":
		st.Counter = 0
	case "toggle_dark":
		st.Dark = !st.Dark
	case "logout":
		*st = appState{Screen: "login", Dark: st.Dark}
	}
	return hit
}

func (d *device) typeText(s string) {
	if d.Foreground != SyntheticPackage {
		return
	}
	st := d.ensureApp(SyntheticPackage)
	switch st.Focus {
	case "username":
		if len(st.Username)+len(s) <= 64 {
			st.Username += s
		}
	case "password":
		st.PasswordLen += len([]rune(s))
	}
}

func (d *device) key(k string) {
	switch k {
	case "home":
		d.Foreground = LauncherPackage
	case "back":
		if d.Foreground == SyntheticPackage {
			st := d.ensureApp(SyntheticPackage)
			if st.Focus != "" {
				st.Focus = ""
				return
			}
		}
		d.Foreground = LauncherPackage
	case "del":
		if d.Foreground == SyntheticPackage {
			st := d.ensureApp(SyntheticPackage)
			if st.Focus == "username" && len(st.Username) > 0 {
				st.Username = st.Username[:len(st.Username)-1]
			} else if st.Focus == "password" && st.PasswordLen > 0 {
				st.PasswordLen--
			}
		}
	}
}

func (d *device) ensureApp(pkg string) *appState {
	if d.Apps == nil {
		d.Apps = map[string]*appState{}
	}
	st := d.Apps[pkg]
	if st == nil {
		st = &appState{Screen: "login"}
		d.Apps[pkg] = st
	}
	return st
}
