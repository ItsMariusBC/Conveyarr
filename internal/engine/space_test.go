//go:build unix

package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A file whose space is reserved must resume even when the disk is full, or it
// would wait forever for the room that it takes itself.
func TestReservedSpaceIsNotAskedTwice(t *testing.T) {
	root := t.TempDir()
	free, _ := diskSpace(root)
	e := &Engine{Config: &Config{}, root: root, items: map[string]*Item{}, boxes: []*seedbox{{}}}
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
	// Other downloads already need all free space, including the reserve.
	free, _ = diskSpace(root)
	if got := e.nextFiles(4, free); len(got) != 1 || got[0].f != small {
		t.Errorf("a reserved file did not resume: %v", got)
	}
}

func TestResumeDoesNotBypassDiskBudget(t *testing.T) {
	e := fileEngine(t)
	it, f := localItem(t, e)
	it.Paused, f.GID, f.Size = true, "a", 1<<60
	fakeAria(t, e, func(m string, _ []json.RawMessage) string {
		if m == "aria2.unpause" {
			t.Error("resumed without disk space")
		}
		return `{"result":[[{"status":"paused"}]]}`
	})
	if err := e.SetPaused(it.Hash, false); err != nil {
		t.Fatal(err)
	}
	e.localTick()
	if !strings.Contains(it.notice, "disque") {
		t.Fatal("no disk warning")
	}
}

func TestUnknownSpaceAllowsDownload(t *testing.T) {
	e := fileEngine(t)
	_, f := localItem(t, e)
	e.root = filepath.Join(e.root, "missing")
	if got := e.nextFiles(1, 1<<60); len(got) != 1 || got[0].f != f {
		t.Fatal("unknown free space prevented download")
	}
}
