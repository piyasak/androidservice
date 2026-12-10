//go:build !windows

package hostinfo

import "syscall"

func diskFreeMB(dir string) (int, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, false
	}
	return int(st.Bavail * uint64(st.Bsize) / (1 << 20)), true
}
