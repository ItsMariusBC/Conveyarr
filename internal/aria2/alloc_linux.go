package aria2

import (
	"os"
	"path/filepath"
	"syscall"
)

// Allocation picks aria2's file-allocation method. falloc avoids fragmentation
// at no cost, but aria2 fails the download on file systems without it (NFS,
// ZFS, some FUSE mounts such as mergerfs), so test the real folder first.
func Allocation(dir string) string {
	f, err := os.CreateTemp(dir, ".conveyarr-falloc-*")
	if err != nil {
		return "none"
	}
	defer os.Remove(filepath.Clean(f.Name()))
	defer f.Close()
	if syscall.Fallocate(int(f.Fd()), 0, 0, 1<<20) != nil {
		return "none"
	}
	return "falloc"
}
