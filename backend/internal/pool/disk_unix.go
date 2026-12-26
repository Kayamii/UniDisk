//go:build unix

package pool

import (
	"io/fs"
	"syscall"
)

// diskFree returns the free space where dir is, and whether it's known.
func diskFree(dir string) (int64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, false
	}
	return int64(st.Bavail) * int64(st.Bsize), true //nolint:unconvert // their types differ between systems
}

// unwritten returns how much of a file has no space on the disk yet.
func unwritten(info fs.FileInfo) int64 {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0
	}
	return max(0, info.Size()-int64(st.Blocks)*512) //nolint:unconvert // as above
}
