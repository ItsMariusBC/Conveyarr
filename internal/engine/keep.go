package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/arr"
)

func (s *stream) copies(ctx context.Context, app arr.Instance, dst string, confirm bool) ([]arr.ImportFile, error) {
	files := make([]arr.StreamFile, len(s.Files))
	for i := range s.Files {
		f := &s.Files[i]
		files[i] = arr.StreamFile{Path: f.Path, Strm: f.Strm, Size: f.Size}
	}
	return app.StreamCopies(ctx, s.Hash, s.Created, s.Folder, dst, files, confirm)
}

// KeepStream attaches a normal local download to the retained torrent. Never
// resubmit the magnet or let the old import count as a successful replacement.
func (e *Engine) KeepStream(ctx context.Context, id string) error {
	e.mu.Lock()
	s := e.streams[id]
	if s == nil {
		e.mu.Unlock()
		return ErrNotFound
	}
	app, _ := e.Config.Get().InstanceFor(s.Category)
	b := e.seedbox(s.Account)
	old := e.items[s.Hash]
	if !app.CanStream() || app.ID != s.AppID || b == nil || s.State != "" {
		e.mu.Unlock()
		return errors.New("vérifie l’application et le compte de streaming")
	}
	if old != nil && (old.StreamID != id || old.Phase != Done || old.Removing != nil) {
		e.mu.Unlock()
		return errors.New("un transfert existe déjà pour ce titre")
	}
	dl, remote := b.dl, s.RemoteID
	e.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if _, err := s.copies(ctx, app, s.Folder, false); err != nil {
		return err
	}
	ts, err := dl.List(ctx, []string{remote})
	t := ts[remote]
	if err != nil || t.ID != remote || t.Hash != "" && !strings.EqualFold(t.Hash, s.Hash) {
		return errors.New("torrent indisponible sur le débrideur")
	}
	files, _ := t.Files()
	plan := planFiles(files, Settings{})
	now := time.Now()
	it := &Item{KeepID: s.ID, Hash: s.Hash, Name: s.Name, Category: s.Category, AppID: s.AppID, Account: s.Account, RemoteID: remote, Want: s.Provider, FromAccount: true, Manual: true, Phase: Remote, AddedAt: now, Priority: now.UnixMilli()}
	for i := range s.Files {
		f := &s.Files[i]
		if !slices.ContainsFunc(plan, func(r *File) bool { return r.Path == f.Path && r.Size == f.Size && r.Percent >= 100 }) {
			return fmt.Errorf("vidéo indisponible sur %s", dl.Name())
		}
		it.Wanted = append(it.Wanted, f.Path)
	}
	if old != nil {
		if err := e.deleteItem(old, false); err != nil {
			return err
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	set := e.Config.Get()
	current, _ := set.InstanceFor(s.Category)
	if e.streams[id] != s || e.seedbox(s.Account) != b || s.RemoteID != remote || e.items[s.Hash] != nil || e.deleting[s.Hash] || app != current {
		return errors.New("le transfert a changé, réessaie")
	}
	if err := e.register(it, nil); err != nil {
		return err
	}
	e.applyTorrent(it, t, set)
	kick(e.kickLocal)
	return e.save(it)
}

func (e *Engine) finishKeeps() {
	e.mu.Lock()
	var ready []*Item
	for _, it := range e.items {
		if it.KeepID != "" && it.Phase == Done && it.Removing == nil {
			ready = append(ready, it)
		}
	}
	e.mu.Unlock()
	for _, it := range ready {
		if e.ctx.Err() != nil {
			return
		}
		if err := e.finishKeep(it); err != nil {
			e.mu.Lock()
			it.arrError = err.Error()
			e.mu.Unlock()
		}
	}
}

func (e *Engine) finishKeep(it *Item) error {
	e.mu.Lock()
	s := e.streams[it.KeepID]
	if it.Imported && s == nil {
		e.mu.Unlock()
		return e.deleteItem(it, true)
	}
	app, _ := e.Config.Get().InstanceFor(it.Category)
	if s == nil || !app.CanStream() || s.AppID != app.ID {
		e.mu.Unlock()
		return errors.New("vérifie l’application de ce titre")
	}
	folder, confirm := it.Folder, !it.KeepRequested.IsZero()
	e.mu.Unlock()
	ctx, cancel := context.WithTimeout(e.ctx, time.Minute)
	defer cancel()
	files, err := s.copies(ctx, app, folder, confirm)
	if err != nil {
		return err
	}
	e.mu.Lock()
	current, _ := e.Config.Get().InstanceFor(it.Category)
	if current != app || e.streams[s.ID] != s || e.items[it.Hash] != it || it.Removing != nil || it.Phase != Done || it.Folder != folder {
		e.mu.Unlock()
		return ErrNotFound
	}
	if !confirm {
		// Persist the intent before POST: a crash or a lost response must never
		// repeat a destructive command.
		if !it.published() || !sameVideos(s, it) {
			e.mu.Unlock()
			return errors.New("les vidéos téléchargées ne correspondent plus au titre")
		}
		it.KeepRequested = time.Now()
		err := e.save(it)
		e.mu.Unlock()
		if err != nil {
			return err
		}
		return app.ManualImport(ctx, files)
	}
	it.Imported = true
	err = e.save(it)
	if err == nil {
		err = e.stopStream(s.ID)
	}
	e.mu.Unlock()
	if err != nil {
		return err
	}
	slog.Info("vidéos importées sur le disque", "nom", s.Name, "app", app.Name)
	return e.deleteItem(it, true)
}

func sameVideos(s *stream, it *Item) bool {
	for i := range s.Files {
		f := &s.Files[i]
		if !slices.ContainsFunc(it.Files, func(r *File) bool { return !r.Skip && r.Size == f.Size && r.Path == f.Path }) {
			return false
		}
	}
	return true
}
