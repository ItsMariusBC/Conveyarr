//go:build unix

package engine

import "syscall"

// diskSpace returns the free and total bytes of the file system of dir.
func diskSpace(dir string) (free, total int64) {
	var st syscall.Statfs_t
	if syscall.Statfs(dir, &st) != nil {
		return -1, -1
	}
	return int64(st.Bavail) * int64(st.Bsize), int64(st.Blocks) * int64(st.Bsize)
}
