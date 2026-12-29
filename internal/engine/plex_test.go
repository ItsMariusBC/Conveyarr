package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func plexItem(t *testing.T, e *Engine) (*Item, string) {
	t.Helper()
	it := streamItem(t, e)
	it.Plex = true
	it.Files[0].Path = "dossier/Été & mer.mkv"
	it.Files[0].Size = 3
	cfg := &e.Config.s
	cfg.StreamURL, cfg.PublicURL = "", ""
	cfg.WebDAVHash, cfg.WebDAVMount = "enabled", t.TempDir()
	return it, filepath.Join(cfg.WebDAVMount, "first", "0-Été & mer.mkv")
}

func TestPlexMount(t *testing.T) {
	t.Parallel()
	e := fileEngine(t)
	it, target := plexItem(t, e)
	dir := e.Config.Get().WebDAVMount
	wait := func() {
		t.Helper()
		e.finalize(it)
		files, _ := os.ReadDir(e.CategoryPath(it.Category))
		if len(files) != 0 || len(e.streams) != 0 || it.Phase != Local || !strings.Contains(it.notice, "WebDAV") {
			t.Fatal("expected a pending transfer", files, it.notice, it.Error)
		}
	}
	wait()
	writeFile(t, filepath.Join(dir, ".conveyarr"), e.mountMarker())
	wait()
	writeFile(t, target, "xx")
	wait()
	writeFile(t, target, "abc")
	e.finalize(it)
	if !it.published() || it.Phase != Done || it.notice != "" {
		t.Fatal(it.Error, it.notice)
	}
	pub := filepath.Join(it.SavePath, it.Folder)
	name := filepath.Join(pub, it.Files[0].Path)
	if link, err := os.Readlink(name); err != nil || link != target {
		t.Fatal(link, err)
	}
	if matches(pub, it.Files[0], "") {
		t.Fatal("normal download accepted a symlink")
	}
	// A crash between rename and the last database write.
	it.Phase, it.Stage = Local, ".conveyarr-test"
	if err := e.save(it); err != nil {
		t.Fatal(err)
	}
	restored, err := New(e.db, e.Config, nil, nil, e.root)
	if err != nil || restored.items[it.Hash].Phase != Done || restored.StreamCount() != 1 {
		t.Fatal(err)
	}
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, name); err != nil {
		t.Fatal(err)
	}
	if restored.items[it.Hash].published() {
		t.Fatal("accepted a substituted link")
	}
	restored.items[it.Hash].Imported = true
	if err := restored.Delete(it.Hash, true); err != nil {
		t.Fatal(err)
	}
	if dst, err := os.Readlink(name); err != nil || dst != dir {
		t.Fatal("deleted another link", err)
	}
	checkFile(t, target, "abc")
}

func TestPlexInterrupted(t *testing.T) {
	t.Parallel()
	e := fileEngine(t)
	it, target := plexItem(t, e)
	writeFile(t, filepath.Join(e.Config.Get().WebDAVMount, ".conveyarr"), e.mountMarker())
	writeFile(t, target, "abc")
	e.finalize(it)
	if it.Phase != Done {
		t.Fatal(it.Error)
	}
	it.Phase, it.Stage = Local, ".conveyarr-test"
	stage := filepath.Join(it.SavePath, it.Stage)
	if err := os.Rename(filepath.Join(it.SavePath, it.Folder), stage); err != nil {
		t.Fatal(err)
	}
	if err := e.save(it); err != nil {
		t.Fatal(err)
	}
	restored, err := New(e.db, e.Config, nil, nil, e.root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(stage); !os.IsNotExist(err) || restored.StreamCount() != 0 {
		t.Fatal("abandoned publication", err)
	}
	restored.ctx = t.Context()
	restored.use(e.boxes[0].dl)
	it = restored.items[it.Hash]
	restored.finalize(it)
	if !it.published() || restored.StreamCount() != 1 {
		t.Fatal(it.Error, it.notice)
	}
	it.Imported = true
	if err := restored.Delete(it.Hash, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(it.SavePath, it.Folder)); !os.IsNotExist(err) {
		t.Fatal("published symlink left behind")
	}
	checkFile(t, target, "abc")
}

func TestPlexChoice(t *testing.T) {
	e := fileEngine(t)
	it, _ := plexItem(t, e)
	set := e.Config.Get()
	set.Arrs[0].Plex = true
	item := &Item{Category: it.Category}
	if err := item.setStreaming(set, nil); err != nil || item.StreamID == "" || !item.Plex {
		t.Fatal(err)
	}
	set.StreamURL = "https://player.test"
	enabled := true
	item = &Item{Category: it.Category}
	if err := item.setStreaming(set, &enabled); err != nil || item.StreamID == "" || item.Plex {
		t.Fatal(err)
	}
	it.StreamID = "../outside"
	if it.validPaths() {
		t.Error("accepted a dangerous title identifier")
	}
}

func TestPlexRevokedDuringWait(t *testing.T) {
	t.Parallel()
	e := fileEngine(t)
	it, _ := plexItem(t, e)
	e.Config.s.WebDAVHash, e.Config.s.WebDAVMount = "", ""
	e.finalize(it)
	restored, err := New(e.db, e.Config, nil, nil, e.root)
	if err != nil || restored.items[it.Hash] == nil || restored.items[it.Hash].Phase != Local {
		t.Fatal("transfer lost after revocation", err)
	}
}
