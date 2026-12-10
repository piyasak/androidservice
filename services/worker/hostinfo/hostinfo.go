// Package hostinfo measures host resources (never advertised numbers) for capacity admission.
package hostinfo

import (
	"bufio"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"github.com/piyasak/androidservice/packages/contracts"
)

// Measure reads CPU count, memory, load and free disk for dir. reservePct of RAM is held back.
func Measure(dir string, reservePct int) contracts.Resources {
	r := contracts.Resources{CPUCount: runtime.NumCPU(), ReservePct: reservePct}
	if f, err := os.Open("/proc/meminfo"); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			fields := strings.Fields(sc.Text())
			if len(fields) < 2 {
				continue
			}
			kb, _ := strconv.Atoi(fields[1])
			switch fields[0] {
			case "MemTotal:":
				r.MemTotalMB = kb / 1024
			case "MemAvailable:":
				r.MemAvailableMB = kb / 1024
			}
		}
		f.Close()
	}
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		if f := strings.Fields(string(b)); len(f) > 0 {
			r.Load1, _ = strconv.ParseFloat(f[0], 64)
		}
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err == nil {
		r.DiskFreeMB = int(st.Bavail * uint64(st.Bsize) / (1 << 20))
	}
	r.SchedulableMemMB = r.MemTotalMB * (100 - reservePct) / 100
	return r
}
