//go:build darwin

package hostinfo

import "golang.org/x/sys/unix"

// memMB reads total RAM and free pages through sysctl (macOS has no /proc/meminfo).
func memMB() (total, available int) {
	if b, err := unix.SysctlUint64("hw.memsize"); err == nil {
		total = int(b >> 20)
	}
	free, err1 := unix.SysctlUint32("vm.page_free_count")
	page, err2 := unix.SysctlUint32("hw.pagesize")
	if err1 == nil && err2 == nil {
		available = int(uint64(free) * uint64(page) >> 20)
	}
	return total, available
}
