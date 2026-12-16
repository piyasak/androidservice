package server

import (
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/piyasak/androidservice/adapters"
)

// Profiles are the owner's hardware templates. Editing one changes only devices created afterwards: a device
// copies its hardware into requested_spec when it is created.

type profilePatch struct {
	Name     *string `json:"name"`
	CPUCores *int    `json:"cpu_cores"`
	RAMMB    *int    `json:"ram_mb"`
	DiskGB   *int    `json:"disk_gb"`
	Width    *int    `json:"width"`
	Height   *int    `json:"height"`
	DPI      *int    `json:"dpi"`
	ABI      *string `json:"abi"`
	// Hardware replaces the template's peripherals as a whole.
	Hardware *adapters.Peripherals `json:"hardware"`
	// EngineDefaults clears the peripherals (each engine's defaults are used).
	EngineDefaults bool `json:"engine_defaults"`
}

func (s *Server) updateProfile(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	var in profilePatch
	if err := decode(c.r, &in); err != nil {
		return err
	}
	return c.tx(s, func(tx pgx.Tx) error {
		var p profileReq
		err := tx.QueryRow(c.ctx, `SELECT name, cpu_cores, ram_mb, disk_gb, width, height, dpi, abi, hardware FROM device_profiles WHERE id=$1 AND tenant_id=$2 FOR UPDATE`,
			id, c.tenantID).Scan(&p.Name, &p.CPUCores, &p.RAMMB, &p.DiskGB, &p.Width, &p.Height, &p.DPI, &p.ABI, &p.Hardware)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		} else if err != nil {
			return err
		}
		set := func(dst *int, v *int) {
			if v != nil {
				*dst = *v
			}
		}
		if in.Name != nil {
			p.Name = *in.Name
		}
		if in.ABI != nil {
			p.ABI = *in.ABI
		}
		if in.Hardware != nil && in.EngineDefaults {
			return unprocessable("invalid_profile", "profile rejected", []string{"hardware and engine_defaults cannot both be set"})
		}
		if in.Hardware != nil {
			p.Hardware = in.Hardware
		} else if in.EngineDefaults {
			p.Hardware = nil
		}
		set(&p.CPUCores, in.CPUCores)
		set(&p.RAMMB, in.RAMMB)
		set(&p.DiskGB, in.DiskGB)
		set(&p.Width, in.Width)
		set(&p.Height, in.Height)
		set(&p.DPI, in.DPI)
		if err := validName(p.Name); err != nil {
			return err
		}
		if err := p.validate(); err != nil {
			return err
		}
		if _, err := tx.Exec(c.ctx, `UPDATE device_profiles SET name=$3, cpu_cores=$4, ram_mb=$5, disk_gb=$6, width=$7, height=$8, dpi=$9, abi=$10, hardware=$11, updated_at=now()
			WHERE id=$1 AND tenant_id=$2`, id, c.tenantID, p.Name, p.CPUCores, p.RAMMB, p.DiskGB, p.Width, p.Height, p.DPI, p.ABI, hwJSON(p.Hardware)); err != nil {
			return err
		}
		if err := c.audit(s, tx, "profile.update", "profile", id, map[string]any{"name": p.Name}); err != nil {
			return err
		}
		return s.profileJSON(c, tx, id)
	})
}

// setDefaultProfile makes a template the one new devices start from (one per tenant).
func (s *Server) setDefaultProfile(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	return c.tx(s, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(c.ctx, `SELECT EXISTS(SELECT 1 FROM device_profiles WHERE id=$1 AND tenant_id=$2)`, id, c.tenantID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return errNotFound
		}
		if _, err := tx.Exec(c.ctx, `UPDATE device_profiles SET is_default=false WHERE tenant_id=$1 AND is_default AND id<>$2`, c.tenantID, id); err != nil {
			return err
		}
		if _, err := tx.Exec(c.ctx, `UPDATE device_profiles SET is_default=true WHERE id=$1 AND tenant_id=$2`, id, c.tenantID); err != nil {
			return err
		}
		if err := c.audit(s, tx, "profile.set_default", "profile", id, nil); err != nil {
			return err
		}
		return s.profileJSON(c, tx, id)
	})
}

// resetProfile puts a template made from a built-in preset back to the preset's hardware, peripherals
// included. Its name and ABI stay as they are.
func (s *Server) resetProfile(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	return c.tx(s, func(tx pgx.Tx) error {
		var preset string
		err := tx.QueryRow(c.ctx, `SELECT preset FROM device_profiles WHERE id=$1 AND tenant_id=$2 FOR UPDATE`, id, c.tenantID).Scan(&preset)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		} else if err != nil {
			return err
		}
		hp, ok := adapters.PresetByID(preset)
		if !ok {
			return unprocessable("not_from_preset", "only a template made from a built-in preset can be reset", nil)
		}
		if _, err := tx.Exec(c.ctx, `UPDATE device_profiles SET cpu_cores=$3, ram_mb=$4, disk_gb=$5, width=$6, height=$7, dpi=$8, hardware=$9, updated_at=now()
			WHERE id=$1 AND tenant_id=$2`, id, c.tenantID, hp.CPUCores, hp.RAMMB, hp.DiskGB, hp.Width, hp.Height, hp.DPI, hwJSON(&hp.Peripherals)); err != nil {
			return err
		}
		if err := c.audit(s, tx, "profile.reset", "profile", id, map[string]any{"preset": preset}); err != nil {
			return err
		}
		return s.profileJSON(c, tx, id)
	})
}

func (s *Server) profileJSON(c *rc, tx pgx.Tx, id string) error {
	js, err := oneJSON(c.ctx, tx, `SELECT p.*, (SELECT count(*) FROM devices d WHERE d.profile_id=p.id AND d.deleted_at IS NULL) AS device_count
		FROM device_profiles p WHERE p.id=$1 AND p.tenant_id=$2`, id, c.tenantID)
	if err != nil {
		return err
	}
	return c.json(200, js)
}

// defaultProfileID is the tenant's default template ("" if it has none).
func defaultProfileID(c *rc, tx pgx.Tx) (string, error) {
	var id string
	err := tx.QueryRow(c.ctx, `SELECT id::text FROM device_profiles WHERE tenant_id=$1 AND is_default`, c.tenantID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}
