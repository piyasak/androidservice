//go:build windows

package localcore

import (
	"fmt"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	jobOnce sync.Once
	jobErr  error
	// job is never closed: the kernel closes it when this process ends, which kills every process in it.
	job windows.Handle
)

// tieChildrenToProcess puts this process in a Job Object with KILL_ON_JOB_CLOSE. Children inherit the job
// (pg_ctl and the postmaster it starts do not break away), so if the app is ended without its shutdown
// running (End task, a crash) Windows stops PostgreSQL with it instead of leaving it running until the
// next launch. Nested jobs need Windows 8 or later.
func tieChildrenToProcess() error {
	jobOnce.Do(func() {
		h, err := windows.CreateJobObject(nil, nil)
		if err != nil {
			jobErr = fmt.Errorf("create job object: %w", err)
			return
		}
		info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
		info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
		if _, err := windows.SetInformationJobObject(h, windows.JobObjectExtendedLimitInformation,
			uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
			_ = windows.CloseHandle(h)
			jobErr = fmt.Errorf("set job limits: %w", err)
			return
		}
		if err := windows.AssignProcessToJobObject(h, windows.CurrentProcess()); err != nil {
			_ = windows.CloseHandle(h)
			jobErr = fmt.Errorf("join job object: %w", err)
			return
		}
		job = h
	})
	return jobErr
}
