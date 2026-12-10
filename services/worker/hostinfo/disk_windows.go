//go:build windows

package hostinfo

import "golang.org/x/sys/windows"

func diskFreeMB(dir string) (int, bool) {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, false
	}
	var free, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(p, &free, &total, &totalFree); err != nil {
		return 0, false
	}
	return int(free / (1 << 20)), true
}
