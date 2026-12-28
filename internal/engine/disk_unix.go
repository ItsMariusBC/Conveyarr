//go:build unix

package engine

import (
	"fmt"
	"os"
	"syscall"
)

func fileID(st os.FileInfo) string {
	s := st.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("%x:%x", s.Dev, s.Ino)
}

// diskSpace returns the free and total bytes of the file system of dir.
func diskSpace(dir string) (free, total int64) {
	var st syscall.Statfs_t
	if syscall.Statfs(dir, &st) != nil {
		return -1, -1
	}
	return int64(st.Bavail) * int64(st.Bsize), int64(st.Blocks) * int64(st.Bsize)
}

// allocated returns the bytes that a file takes on the disk, 0 if there is no
// such file. It differs from the size: aria2 may write anywhere in the file, or
// reserve all of it first.
func allocated(path string) int64 {
	var st syscall.Stat_t
	if syscall.Stat(path, &st) != nil {
		return 0
	}
	return int64(st.Blocks) * 512
}
