//go:build !darwin && !windows

package hostinfo

// memMB is unused where /proc/meminfo exists (Linux).
func memMB() (total, available int) { return 0, 0 }
