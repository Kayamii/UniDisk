//go:build !unix

package pool

import "io/fs"

// Not known here: only the limit for the spool counts.
func diskFree(string) (int64, bool)    { return 0, false }
func unwritten(info fs.FileInfo) int64 { return 0 }
