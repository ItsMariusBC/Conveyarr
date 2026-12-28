//go:build unix

package engine

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A file whose space is reserved must resume even when the disk is full, or it
// would wait forever for the room that it takes itself.
func TestReservedSpaceIsNotAskedTwice(t *testing.T) {
	root := t.TempDir()
	free, _ := diskSpace(root)
	e := &Engine{root: root, items: map[string]*Item{}}
	add := func(hash string, size int64) *File {
		f := &File{ID: hash, Path: "film.mkv", Size: size, Percent: 100, url: "http://x/"}
		e.items[hash] = &Item{Hash: hash, Phase: Local, Files: []*File{f}}
		return f
	}
	add("huge", free)
	if got := e.nextFiles(4, 0); len(got) != 0 {
		t.Fatal("a file larger than the free space was started")
	}
	if e.items["huge"].notice == "" {
		t.Error("the user is not told why it waits")
	}
	if !e.items["huge"].Files[0].next.After(time.Now()) {
		t.Error("it must wait before the next try")
	}

	small := add("small", 8<<20)
	path := e.partPath(e.items["small"], small)
	os.MkdirAll(filepath.Dir(path), 0o777)
	if err := os.WriteFile(path, make([]byte, 8<<20), 0o666); err != nil {
		t.Fatal(err)
	}
	if n := e.missingSpace(e.items["small"], small); n != 0 {
		t.Errorf("%d bytes counted again", n)
	}
	// Other downloads need everything that is left above the reserve.
	free, _ = diskSpace(root)
	if got := e.nextFiles(4, free-diskReserve-1<<20); len(got) != 1 || got[0].f != small {
		t.Errorf("a reserved file did not resume: %v", got)
	}
}
