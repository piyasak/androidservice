//go:build darwin

package avd

import "golang.org/x/sys/unix"

// cloneFile makes an APFS copy-on-write clone (fails on other filesystems; the caller then copies).
func cloneFile(src, dst string) error { return unix.Clonefile(src, dst, unix.CLONE_NOFOLLOW) }
