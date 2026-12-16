package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/piyasak/androidservice/adapters"
	"github.com/piyasak/androidservice/adapters/mock"
	"github.com/piyasak/androidservice/packages/contracts/workflow"
	"github.com/piyasak/androidservice/services/control-plane/internal/artifacts"
	"github.com/piyasak/androidservice/services/control-plane/internal/auth"
)

// DemoUsers are created by the seed (synthetic, clearly labeled demo accounts).
var DemoUsers = []struct{ Email, Role string }{
	{"owner@demo.local", "owner"}, {"admin@demo.local", "admin"}, {"operator@demo.local", "operator"},
	{"viewer@demo.local", "viewer"}, {"auditor@demo.local", "auditor"},
}

// Seed creates synthetic demo data (idempotent). It is only run when SEED_DEMO=true.
func (s *Server) Seed(ctx context.Context) error {
	pw := s.cfg.DemoPassword
	if pw == "" {
		pw = auth.RandomToken("", 12)
		slog.Warn("DEMO_PASSWORD not set; generated a demo password for this database", "password", pw)
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		return err
	}
	var demoID string
	err = s.db.System(ctx, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM tenants WHERE slug='demo')`).Scan(&exists); err != nil || exists {
			if exists {
				return tx.QueryRow(ctx, `SELECT id::text FROM tenants WHERE slug='demo'`).Scan(&demoID)
			}
			return err
		}
		demoID, err = s.seedTenant(ctx, tx, "Demo Tenant (synthetic data)", "demo", "demo.local", hash, true)
		if err != nil {
			return err
		}
		_, err = s.seedTenant(ctx, tx, "Acme QA (synthetic data)", "acme-demo", "acme.local", hash, false)
		return err
	})
	if err != nil {
		return err
	}
	if s.cfg.DevEnrollFile != "" {
		tok := auth.RandomToken("dfe_", 32)
		err := s.db.System(ctx, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO enrollment_tokens(tenant_id,name,token_hash,expires_at) VALUES ($1,'dev-local',$2,$3)`, demoID, auth.HashToken(tok), time.Now().Add(24*time.Hour))
			return err
		})
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(s.cfg.DevEnrollFile), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(s.cfg.DevEnrollFile, []byte(tok), 0o600); err != nil {
			return err
		}
		slog.Info("wrote development enrollment token", "file", s.cfg.DevEnrollFile)
	}
	return nil
}

func (s *Server) seedTenant(ctx context.Context, tx pgx.Tx, name, slug, domain, hash string, full bool) (string, error) {
	var tid string
	if err := tx.QueryRow(ctx, `INSERT INTO tenants(name, slug, is_demo, settings) VALUES ($1,$2,true,'{"artifact_retention_days":14,"reserve_pct":20}') RETURNING id::text`, name, slug).Scan(&tid); err != nil {
		return "", err
	}
	users := DemoUsers
	if !full {
		users = DemoUsers[:1]
	}
	for _, u := range users {
		email := strings.Replace(u.Email, "demo.local", domain, 1)
		var uid string
		if err := tx.QueryRow(ctx, `INSERT INTO users(email, display_name, password_hash) VALUES ($1,$2,$3)
			ON CONFLICT (email) DO UPDATE SET email=EXCLUDED.email RETURNING id::text`, email, strings.Title(u.Role)+" (demo)", hash).Scan(&uid); err != nil { //nolint:staticcheck
			return "", err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO memberships(tenant_id,user_id,role) VALUES ($1,$2,$3)`, tid, uid, u.Role); err != nil {
			return "", err
		}
	}
	if err := s.seedCatalog(ctx, tx, tid, true); err != nil {
		return "", err
	}
	return tid, s.audit(ctx, tx, tid, "system", "seed", "tenant.seed", "tenant", tid, "success", "", map[string]any{"synthetic": true})
}

// seedCatalog adds the built-in profiles, mock images, synthetic test app, its synthetic secret and the
// published demo workflow to a tenant. withRedroid also lists the (unapproved) Redroid image.
func (s *Server) seedCatalog(ctx context.Context, tx pgx.Tx, tid string, withRedroid bool) error {
	profiles := [][]any{
		{"phone-small", 2, 2048, 8, 720, 1280, 320, "x86_64", "14"},
		{"phone-large", 4, 4096, 16, 1080, 2400, 420, "x86_64", "14"},
		{"tablet-arm64", 4, 4096, 16, 1600, 2560, 320, "arm64-v8a", "14"},
	}
	if s.cfg.LocalMode {
		// The desktop app gets the hardware presets for this computer's CPU only: a profile it cannot run
		// would only be a dead end.
		profiles = nil
		if err := ensurePresetProfiles(ctx, tx, tid, hostABI()); err != nil {
			return err
		}
	}
	for _, p := range profiles {
		if _, err := tx.Exec(ctx, `INSERT INTO device_profiles(tenant_id,name,cpu_cores,ram_mb,disk_gb,width,height,dpi,abi,android_version) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
			append([]any{tid}, p...)...); err != nil {
			return err
		}
	}
	images := [][]any{
		{"mock-android-14-x86_64", "mock", "x86_64", "14", "builtin/mock", "Simulated runtime; no Android image is executed or redistributed.", true},
		{"mock-android-14-arm64", "mock", "arm64-v8a", "14", "builtin/mock", "Simulated runtime; no Android image is executed or redistributed.", true},
	}
	if withRedroid {
		images = append(images, []any{"redroid-14-x86_64", "redroid", "x86_64", "14", "redroid/redroid:14.0.0-latest",
			"AOSP-based community image. Verify provenance, license and redistribution terms before approving. No GMS/Play.", false})
	}
	for _, im := range images {
		if _, err := tx.Exec(ctx, `INSERT INTO android_images(tenant_id,name,engine,abi,android_version,source_ref,license_note,approved) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
			append([]any{tid}, im...)...); err != nil {
			return err
		}
	}
	if err := s.ensureAVDCatalog(ctx, tx, tid); err != nil {
		return err
	}
	// Built-in synthetic test app (mock engine only).
	artID := uuid.NewString()
	size, sha, err := s.store.Put(artifacts.Key(tid, artID), strings.NewReader(string(mock.SyntheticAPK)), 1<<20)
	if err != nil {
		return err
	}
	if h := sha256.Sum256(mock.SyntheticAPK); hex.EncodeToString(h[:]) != sha {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO artifacts(id,tenant_id,kind,content_type,size_bytes,sha256,storage_key) VALUES ($1,$2,'apk','application/vnd.android.package-archive',$3,$4,$5)`,
		artID, tid, size, sha, artifacts.Key(tid, artID)); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO apps(tenant_id,package_name,version_name,sha256,size_bytes,artifact_id,approved,builtin) VALUES ($1,$2,'1.0.0',$3,$4,$5,true,true)`,
		tid, mock.SyntheticPackage, sha, size, artID); err != nil {
		return err
	}
	// Synthetic credential for the synthetic app (random, encrypted at rest; not a real account).
	val := auth.RandomToken("syn-", 9)
	ct, nonce, err := s.box.Seal(tid, "synthetic-app-password", []byte(val))
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO secret_refs(tenant_id,name,ciphertext,nonce) VALUES ($1,'synthetic-app-password',$2,$3)`, tid, ct, nonce); err != nil {
		return err
	}
	g, err := workflow.Parse([]byte(workflow.SyntheticDemo))
	if err != nil {
		return err
	}
	wfID, err := s.insertWorkflow(ctx, tx, tid, "", "Synthetic login and add items", "Demo workflow against the built-in synthetic test app (mock engine).", g)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE workflow_versions SET status='published', published_at=now() WHERE workflow_id=$1 AND version=1`, wfID); err != nil {
		return err
	}
	return nil
}

// AVDImageSourceRef and AVDImageSourceRefX86 are the Android SDK system images of the built-in avd catalog
// entries ('/' form of the sdkmanager id; the avd adapter accepts both forms): arm64 for Apple Silicon Macs,
// x86_64 for Windows PCs (and Linux hosts with KVM).
const (
	AVDImageSourceRef    = "system-images/android-35/google_apis_playstore/arm64-v8a"
	AVDImageSourceRefX86 = "system-images/android-35/google_apis_playstore/x86_64"
)

type avdEntry struct{ profile, image, abi, ref string }

var avdEntries = []avdEntry{
	{"phone-arm64", "android-15-google-play-arm64", "arm64-v8a", AVDImageSourceRef},
	{"phone-x86_64", "android-15-google-play-x86_64", "x86_64", AVDImageSourceRefX86},
}

// hostABI is the Android ABI this computer's CPU runs natively ("" if none).
func hostABI() string {
	switch runtime.GOARCH {
	case "arm64":
		return "arm64-v8a"
	case "amd64":
		return "x86_64"
	}
	return ""
}

// ensureAVDCatalog adds, if missing, a phone profile and an image record for real Android 15 on the
// Android Emulator. In local (desktop) mode only the entry for this computer's CPU is added, approved: the
// owner installs that image through first-launch setup. A server tenant gets both, and its owner approves
// them in the catalog. Idempotent.
func (s *Server) ensureAVDCatalog(ctx context.Context, tx pgx.Tx, tid string) error {
	if s.cfg.LocalMode {
		// Installs from before the presets get them on their next start.
		if err := ensurePresetProfiles(ctx, tx, tid, hostABI()); err != nil {
			return err
		}
	}
	for _, e := range avdEntries {
		if s.cfg.LocalMode && e.abi != hostABI() {
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO device_profiles(tenant_id,name,cpu_cores,ram_mb,disk_gb,width,height,dpi,abi,android_version)
			VALUES ($1,$2,4,4096,8,1080,2400,420,$3,'15') ON CONFLICT (tenant_id,name) DO NOTHING`, tid, e.profile, e.abi); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO android_images(tenant_id,name,engine,abi,android_version,source_ref,license_note,approved)
			VALUES ($1,$2,'avd',$3,'15',$4,$5,$6) ON CONFLICT (tenant_id,name) DO NOTHING`,
			tid, e.image, e.abi, e.ref, "Real Android 15 with Google Play (Android Emulator system image). Downloaded from Google by the owner under the Android SDK licence; not redistributed by DroidFleet.",
			s.cfg.LocalMode); err != nil {
			return err
		}
	}
	return nil
}

// ensurePresetProfiles adds, once per tenant, a profile named after each built-in hardware preset for one ABI
// and makes the mid-range phone the default template if the tenant has none. It records that it ran in the
// tenant settings, so a template the owner deletes is not brought back at the next start. A profile the
// owner already has under a preset's name is left as it is. No-op for an unknown ABI.
func ensurePresetProfiles(ctx context.Context, tx pgx.Tx, tid, abi string) error {
	if abi == "" {
		return nil
	}
	var done bool
	if err := tx.QueryRow(ctx, `SELECT coalesce((settings->>'hw_presets_seeded')::boolean, false) FROM tenants WHERE id=$1`, tid).Scan(&done); err != nil {
		return err
	}
	if done {
		return nil
	}
	for _, p := range adapters.HardwarePresets {
		hw, _ := json.Marshal(p.Peripherals)
		if _, err := tx.Exec(ctx, `INSERT INTO device_profiles(tenant_id,name,cpu_cores,ram_mb,disk_gb,width,height,dpi,abi,android_version,preset,hardware)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,'15',$2,$10) ON CONFLICT (tenant_id,name) DO NOTHING`,
			tid, p.ID, p.CPUCores, p.RAMMB, p.DiskGB, p.Width, p.Height, p.DPI, abi, hw); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE device_profiles SET is_default=true WHERE tenant_id=$1 AND name=$2
		AND NOT EXISTS (SELECT 1 FROM device_profiles WHERE tenant_id=$1 AND is_default)`, tid, DefaultPreset); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE tenants SET settings = settings || '{"hw_presets_seeded": true}'::jsonb WHERE id=$1`, tid)
	return err
}

// DefaultPreset is the built-in template new devices start from until the owner picks another.
const DefaultPreset = "phone-mid"

// backfillPresetPeripherals gives templates made from a built-in preset before templates had peripherals the
// preset's peripherals. Idempotent: only templates with none are changed.
func (s *Server) backfillPresetPeripherals(ctx context.Context) error {
	return s.db.System(ctx, func(tx pgx.Tx) error {
		for _, p := range adapters.HardwarePresets {
			hw, _ := json.Marshal(p.Peripherals)
			if _, err := tx.Exec(ctx, `UPDATE device_profiles SET hardware=$2 WHERE preset=$1 AND hardware IS NULL`, p.ID, hw); err != nil {
				return err
			}
		}
		return nil
	})
}
