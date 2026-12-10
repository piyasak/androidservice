//go:build !windows

package localcore

import (
	"errors"
	"os"
)

// checkNotRoot refuses to run as root: PostgreSQL will not initialise as root, and a desktop app has no reason to.
func checkNotRoot() error {
	if os.Geteuid() == 0 {
		return errors.New("DroidFleet Desktop must not run as root; start it as your normal user")
	}
	return nil
}
