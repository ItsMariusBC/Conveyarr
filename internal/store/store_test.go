package store

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestClosedDatabaseIsNotMissingData(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	var v string
	if _, err := db.GetMeta("settings", &v); err == nil {
		t.Fatal("read failure treated as missing settings")
	}
}

func TestRemovalTransaction(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.PutItem("a", "item"); err != nil {
		t.Fatal(err)
	}
	if err := db.PutTorrent("a", []byte("file")); err != nil {
		t.Fatal(err)
	}
	if _, err := db.FinishRemoval("a", []string{"remote"}, make(chan int)); err == nil {
		t.Fatal("accepted invalid history")
	}
	if len(db.History()) != 0 || string(db.GetTorrent("a")) != "file" {
		t.Fatal("partial removal")
	}
	seq, err := db.FinishRemoval("a", []string{"remote"}, "removed")
	if err != nil {
		t.Fatal(err)
	}
	var queue []string
	if _, err := db.GetMeta("removalQueue", &queue); err != nil || len(queue) != 1 || queue[0] != "remote" || db.GetTorrent("a") != nil {
		t.Fatal("incomplete removal", queue, err)
	}
	if err := db.UpdateHistory(seq, "imported"); err != nil {
		t.Fatal(err)
	}
	if h := db.History(); len(h) != 1 || string(h[0]) != `"imported"` {
		t.Fatal("missing import", h)
	}
}

func TestUnchangedItemDoesNotWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	save := func() []byte {
		t.Helper()
		if err := db.PutItem("a", "waiting"); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	if !bytes.Equal(save(), save()) {
		t.Error("unchanged item triggered a write")
	}
}
