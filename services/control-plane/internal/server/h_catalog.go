package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/piyasak/androidservice/adapters"
	"github.com/piyasak/androidservice/services/control-plane/internal/artifacts"
)

var reName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9 ._-]{0,63}$`)

func validName(n string) error {
	if !reName.MatchString(n) {
		return badRequest("name must be 1-64 chars: letters, digits, space, . _ -")
	}
	return nil
}

// ---- profiles (F03) ----

type profileReq struct {
	Name     string `json:"name"`
	CPUCores int    `json:"cpu_cores"`
	RAMMB    int    `json:"ram_mb"`
	DiskGB   int    `json:"disk_gb"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	DPI      int    `json:"dpi"`
	ABI      string `json:"abi"`
	// AndroidVersion is kept for older clients; a device runs the Android version of its image.
	AndroidVersion string `json:"android_version"`
	// Preset, if set, names a built-in hardware preset; hardware fields left out (zero) take its values.
	Preset string `json:"preset"`
	// Hardware is the rest of the template (cameras, sensors, screen behaviour); nil with a preset takes the
	// preset's, nil without one leaves each engine's defaults.
	Hardware *adapters.Peripherals `json:"hardware"`
	// EngineDefaults asks for no peripherals at all (each engine's defaults), even with a preset.
	EngineDefaults bool `json:"engine_defaults"`
}

// applyPreset fills the hardware fields the request left out from its preset.
func (p *profileReq) applyPreset() error {
	if p.Preset == "" {
		return nil
	}
	hp, ok := adapters.PresetByID(p.Preset)
	if !ok {
		return unprocessable("invalid_profile", "profile rejected", []string{"unknown preset " + strconv.Quote(p.Preset)})
	}
	fill := func(v *int, def int) {
		if *v == 0 {
			*v = def
		}
	}
	fill(&p.CPUCores, hp.CPUCores)
	fill(&p.RAMMB, hp.RAMMB)
	fill(&p.DiskGB, hp.DiskGB)
	fill(&p.Width, hp.Width)
	fill(&p.Height, hp.Height)
	fill(&p.DPI, hp.DPI)
	if p.Hardware == nil && !p.EngineDefaults {
		hw := hp.Peripherals
		p.Hardware = &hw
	}
	return nil
}

func (s *Server) listHardwarePresets(c *rc) error {
	return c.json(200, map[string]any{"items": adapters.HardwarePresets})
}

func (p profileReq) validate() error {
	var errs []string
	if p.CPUCores < 1 || p.CPUCores > 64 {
		errs = append(errs, "cpu_cores must be 1..64")
	}
	if p.RAMMB < 512 || p.RAMMB > 262144 {
		errs = append(errs, "ram_mb must be 512..262144")
	}
	if p.DiskGB < 1 || p.DiskGB > 4096 {
		errs = append(errs, "disk_gb must be 1..4096")
	}
	if p.Width < 240 || p.Height < 240 || p.Width > 7680 || p.Height > 7680 {
		errs = append(errs, "display must be 240..7680 px per side")
	}
	if p.DPI < 72 || p.DPI > 800 {
		errs = append(errs, "dpi must be 72..800")
	}
	if p.ABI != "x86_64" && p.ABI != "arm64-v8a" {
		errs = append(errs, "abi must be x86_64 or arm64-v8a")
	}
	if p.Hardware != nil {
		if p.EngineDefaults {
			errs = append(errs, "hardware and engine_defaults cannot both be set")
		}
		errs = append(errs, p.Hardware.Validate()...)
	}
	if len(errs) > 0 {
		return unprocessable("invalid_profile", "profile rejected", errs)
	}
	return nil
}

func (s *Server) listProfiles(c *rc) error {
	return c.tx(s, func(tx pgx.Tx) error {
		js, err := allJSON(c.ctx, tx, `SELECT p.*, (SELECT count(*) FROM devices d WHERE d.profile_id=p.id AND d.deleted_at IS NULL) AS device_count
			FROM device_profiles p WHERE tenant_id=$1 ORDER BY name`, c.tenantID)
		if err != nil {
			return err
		}
		return c.json(200, map[string]any{"items": js})
	})
}

func (s *Server) createProfile(c *rc) error {
	var p profileReq
	if err := decode(c.r, &p); err != nil {
		return err
	}
	if err := validName(p.Name); err != nil {
		return err
	}
	if err := p.applyPreset(); err != nil {
		return err
	}
	if err := p.validate(); err != nil {
		return err
	}
	return c.tx(s, func(tx pgx.Tx) error {
		var id string
		err := tx.QueryRow(c.ctx, `INSERT INTO device_profiles(tenant_id,name,cpu_cores,ram_mb,disk_gb,width,height,dpi,abi,android_version,preset,hardware)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING id::text`, c.tenantID, p.Name, p.CPUCores, p.RAMMB, p.DiskGB, p.Width, p.Height, p.DPI, p.ABI, p.AndroidVersion, p.Preset, hwJSON(p.Hardware)).Scan(&id)
		if err != nil {
			return err
		}
		if err := c.audit(s, tx, "profile.create", "profile", id, map[string]any{"name": p.Name, "preset": p.Preset}); err != nil {
			return err
		}
		js, err := oneJSON(c.ctx, tx, `SELECT * FROM device_profiles WHERE id=$1`, id)
		if err != nil {
			return err
		}
		return c.json(201, js)
	})
}

func (s *Server) deleteProfile(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	return c.tx(s, func(tx pgx.Tx) error {
		var inUse bool
		if err := tx.QueryRow(c.ctx, `SELECT EXISTS(SELECT 1 FROM devices WHERE profile_id=$1)`, id).Scan(&inUse); err != nil {
			return err
		}
		if inUse {
			return conflict("in_use", "profile is referenced by devices")
		}
		var wasDefault bool
		err := tx.QueryRow(c.ctx, `DELETE FROM device_profiles WHERE id=$1 AND tenant_id=$2 RETURNING is_default`, id, c.tenantID).Scan(&wasDefault)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		} else if err != nil {
			return err
		}
		if wasDefault {
			// The built-in mid-range phone takes over as default, if the tenant still has it.
			if _, err := tx.Exec(c.ctx, `UPDATE device_profiles SET is_default=true WHERE tenant_id=$1 AND name=$2`, c.tenantID, DefaultPreset); err != nil {
				return err
			}
		}
		_ = c.audit(s, tx, "profile.delete", "profile", id, nil)
		c.w.WriteHeader(204)
		return nil
	})
}

// ---- images ----

func (s *Server) listImages(c *rc) error {
	return c.tx(s, func(tx pgx.Tx) error {
		js, err := allJSON(c.ctx, tx, `SELECT * FROM android_images WHERE tenant_id=$1 ORDER BY name`, c.tenantID)
		if err != nil {
			return err
		}
		return c.json(200, map[string]any{"items": js})
	})
}

var reImageRef = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._/:@-]{0,254}$`)

func (s *Server) createImage(c *rc) error {
	var req struct {
		Name           string `json:"name"`
		Engine         string `json:"engine"`
		ABI            string `json:"abi"`
		AndroidVersion string `json:"android_version"`
		SourceRef      string `json:"source_ref"`
		LicenseNote    string `json:"license_note"`
	}
	if err := decode(c.r, &req); err != nil {
		return err
	}
	if err := validName(req.Name); err != nil {
		return err
	}
	switch req.Engine {
	case adapters.EngineMock, adapters.EngineRedroid, adapters.EngineCuttlefish, adapters.EngineAVD, adapters.EngineADB:
	default:
		return badRequest("unknown engine")
	}
	if !reImageRef.MatchString(req.SourceRef) {
		return badRequest("source_ref must be an image reference or path (no spaces or shell characters)")
	}
	if len(req.LicenseNote) > 2000 {
		return badRequest("license_note too long")
	}
	return c.tx(s, func(tx pgx.Tx) error {
		var id string
		err := tx.QueryRow(c.ctx, `INSERT INTO android_images(tenant_id,name,engine,abi,android_version,source_ref,license_note,approved)
			VALUES ($1,$2,$3,$4,$5,$6,$7,false) RETURNING id::text`, c.tenantID, req.Name, req.Engine, req.ABI, req.AndroidVersion, req.SourceRef, req.LicenseNote).Scan(&id)
		if err != nil {
			return err
		}
		_ = c.audit(s, tx, "image.create", "image", id, map[string]any{"name": req.Name, "engine": req.Engine})
		js, err := oneJSON(c.ctx, tx, `SELECT * FROM android_images WHERE id=$1`, id)
		if err != nil {
			return err
		}
		return c.json(201, js)
	})
}

func (s *Server) approveImage(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	var req struct {
		LicenseReviewed bool `json:"license_reviewed"`
	}
	if err := decode(c.r, &req); err != nil {
		return err
	}
	if !req.LicenseReviewed {
		return badRequest("confirm license_reviewed=true: image source and redistribution terms must be checked before approval")
	}
	return c.tx(s, func(tx pgx.Tx) error {
		tag, err := tx.Exec(c.ctx, `UPDATE android_images SET approved=true WHERE id=$1 AND tenant_id=$2`, id, c.tenantID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errNotFound
		}
		_ = c.audit(s, tx, "image.approve", "image", id, nil)
		return c.json(200, map[string]any{"id": id, "approved": true})
	})
}

func (s *Server) deleteImage(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	return c.tx(s, func(tx pgx.Tx) error {
		var inUse bool
		if err := tx.QueryRow(c.ctx, `SELECT EXISTS(SELECT 1 FROM devices WHERE image_id=$1)`, id).Scan(&inUse); err != nil {
			return err
		}
		if inUse {
			return conflict("in_use", "image is referenced by devices")
		}
		tag, err := tx.Exec(c.ctx, `DELETE FROM android_images WHERE id=$1 AND tenant_id=$2`, id, c.tenantID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errNotFound
		}
		_ = c.audit(s, tx, "image.delete", "image", id, nil)
		c.w.WriteHeader(204)
		return nil
	})
}

// ---- apps (F05) ----

func (s *Server) listApps(c *rc) error {
	return c.tx(s, func(tx pgx.Tx) error {
		js, err := allJSON(c.ctx, tx, `SELECT id, package_name, version_name, sha256, size_bytes, approved, builtin, created_at FROM apps WHERE tenant_id=$1 ORDER BY package_name, created_at`, c.tenantID)
		if err != nil {
			return err
		}
		return c.json(200, map[string]any{"items": js})
	})
}

const maxAPKBytes = 512 << 20

func (s *Server) uploadApp(c *rc) error {
	c.r.Body = limitBody(c.w, c.r, maxAPKBytes+(1<<20))
	mr, err := c.r.MultipartReader()
	if err != nil {
		return badRequest("multipart/form-data with fields package_name, version_name and file apk required")
	}
	var pkg, ver, artifactID string
	var size int64
	var sha string
	for {
		part, err := mr.NextPart()
		if err != nil {
			break
		}
		switch part.FormName() {
		case "package_name":
			b, _ := io.ReadAll(io.LimitReader(part, 256))
			pkg = strings.TrimSpace(string(b))
		case "version_name":
			b, _ := io.ReadAll(io.LimitReader(part, 64))
			ver = strings.TrimSpace(string(b))
		case "apk":
			if pkg == "" {
				return badRequest("send package_name before the apk file")
			}
			artifactID = uuid.NewString()
			size, sha, err = s.store.Put(artifacts.Key(c.tenantID, artifactID), part, maxAPKBytes)
			if err != nil {
				return badRequest("upload failed: %v", err)
			}
		}
	}
	if err := adapters.ValidPackage("upload", pkg); err != nil {
		return badRequest("invalid package_name")
	}
	if artifactID == "" || size == 0 {
		return badRequest("apk file required")
	}
	return c.tx(s, func(tx pgx.Tx) error {
		if _, err := tx.Exec(c.ctx, `INSERT INTO artifacts(id, tenant_id, kind, content_type, size_bytes, sha256, storage_key)
			VALUES ($1,$2,'apk','application/vnd.android.package-archive',$3,$4,$5)`, artifactID, c.tenantID, size, sha, artifacts.Key(c.tenantID, artifactID)); err != nil {
			return err
		}
		var id string
		err := tx.QueryRow(c.ctx, `INSERT INTO apps(tenant_id, package_name, version_name, sha256, size_bytes, artifact_id, approved)
			VALUES ($1,$2,$3,$4,$5,$6,false) RETURNING id::text`, c.tenantID, pkg, ver, sha, size, artifactID).Scan(&id)
		if err != nil {
			return err
		}
		_ = c.audit(s, tx, "app.upload", "app", id, map[string]any{"package": pkg, "sha256": sha})
		return c.json(201, map[string]any{"id": id, "package_name": pkg, "sha256": sha, "size_bytes": size, "approved": false})
	})
}

func (s *Server) approveApp(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	var req struct {
		SHA256 string `json:"sha256"`
	}
	if err := decode(c.r, &req); err != nil {
		return err
	}
	return c.tx(s, func(tx pgx.Tx) error {
		// The approver must restate the hash they reviewed; approval is bound to exact bytes.
		tag, err := tx.Exec(c.ctx, `UPDATE apps SET approved=true, approved_by=$3 WHERE id=$1 AND tenant_id=$2 AND sha256=$4`, id, c.tenantID, c.user.ID, req.SHA256)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return unprocessable("hash_mismatch", "app not found or sha256 does not match the uploaded file", nil)
		}
		_ = c.audit(s, tx, "app.approve", "app", id, map[string]any{"sha256": req.SHA256})
		return c.json(200, map[string]any{"id": id, "approved": true})
	})
}

func (s *Server) deleteApp(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	return c.tx(s, func(tx pgx.Tx) error {
		tag, err := tx.Exec(c.ctx, `DELETE FROM apps WHERE id=$1 AND tenant_id=$2 AND NOT builtin`, id, c.tenantID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errNotFound
		}
		_ = c.audit(s, tx, "app.delete", "app", id, nil)
		c.w.WriteHeader(204)
		return nil
	})
}

// ---- integrations ----

func (s *Server) listIntegrations(c *rc) error {
	return c.tx(s, func(tx pgx.Tx) error {
		js, err := allJSON(c.ctx, tx, `SELECT * FROM http_integrations WHERE tenant_id=$1 ORDER BY name`, c.tenantID)
		if err != nil {
			return err
		}
		return c.json(200, map[string]any{"items": js})
	})
}

func (s *Server) createIntegration(c *rc) error {
	var req struct {
		Name         string `json:"name"`
		BaseURL      string `json:"base_url"`
		AllowPrivate bool   `json:"allow_private"`
	}
	if err := decode(c.r, &req); err != nil {
		return err
	}
	if err := validName(req.Name); err != nil {
		return err
	}
	u, err := url.Parse(req.BaseURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return badRequest("base_url must be an absolute http(s) URL without credentials, query or fragment")
	}
	return c.tx(s, func(tx pgx.Tx) error {
		var id string
		if err := tx.QueryRow(c.ctx, `INSERT INTO http_integrations(tenant_id,name,base_url,allow_private) VALUES ($1,$2,$3,$4) RETURNING id::text`,
			c.tenantID, req.Name, strings.TrimRight(req.BaseURL, "/"), req.AllowPrivate).Scan(&id); err != nil {
			return err
		}
		_ = c.audit(s, tx, "integration.create", "integration", id, map[string]any{"name": req.Name, "base_url": req.BaseURL})
		return c.json(201, map[string]any{"id": id})
	})
}

func (s *Server) deleteIntegration(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	return c.tx(s, func(tx pgx.Tx) error {
		tag, err := tx.Exec(c.ctx, `DELETE FROM http_integrations WHERE id=$1 AND tenant_id=$2`, id, c.tenantID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errNotFound
		}
		_ = c.audit(s, tx, "integration.delete", "integration", id, nil)
		c.w.WriteHeader(204)
		return nil
	})
}

// ---- secrets (values are write-only) ----

func (s *Server) listSecrets(c *rc) error {
	return c.tx(s, func(tx pgx.Tx) error {
		js, err := allJSON(c.ctx, tx, `SELECT id, name, created_at, rotated_at FROM secret_refs WHERE tenant_id=$1 ORDER BY name`, c.tenantID)
		if err != nil {
			return err
		}
		return c.json(200, map[string]any{"items": js})
	})
}

func (s *Server) putSecret(c *rc) error {
	var req struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	if err := decode(c.r, &req); err != nil {
		return err
	}
	if !regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,64}$`).MatchString(req.Name) {
		return badRequest("secret name must match [a-zA-Z0-9_.-]{1,64}")
	}
	if req.Value == "" || len(req.Value) > 1024 {
		return badRequest("value must be 1..1024 bytes")
	}
	ct, nonce, err := s.box.Seal(c.tenantID, req.Name, []byte(req.Value))
	if err != nil {
		return err
	}
	return c.tx(s, func(tx pgx.Tx) error {
		var id string
		err := tx.QueryRow(c.ctx, `INSERT INTO secret_refs(tenant_id,name,ciphertext,nonce,created_by) VALUES ($1,$2,$3,$4,$5)
			ON CONFLICT (tenant_id,name) DO UPDATE SET ciphertext=EXCLUDED.ciphertext, nonce=EXCLUDED.nonce, rotated_at=$6
			RETURNING id::text`, c.tenantID, req.Name, ct, nonce, c.user.ID, time.Now()).Scan(&id)
		if err != nil {
			return err
		}
		_ = c.audit(s, tx, "secret.put", "secret", id, map[string]any{"name": req.Name})
		return c.json(201, map[string]any{"id": id, "name": req.Name})
	})
}

func (s *Server) deleteSecret(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	return c.tx(s, func(tx pgx.Tx) error {
		tag, err := tx.Exec(c.ctx, `DELETE FROM secret_refs WHERE id=$1 AND tenant_id=$2`, id, c.tenantID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errNotFound
		}
		_ = c.audit(s, tx, "secret.delete", "secret", id, nil)
		c.w.WriteHeader(204)
		return nil
	})
}

// hwJSON is a template's peripherals for the hardware column (NULL for the engines' defaults).
func hwJSON(hw *adapters.Peripherals) []byte {
	if hw == nil {
		return nil
	}
	b, _ := json.Marshal(hw)
	return b
}
