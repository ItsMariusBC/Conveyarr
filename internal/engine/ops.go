package engine

import (
	"context"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/arr"
)

// Record is a finished story, kept in the history.
type Record struct {
	Name     string `json:"name"`
	Category string `json:"category"`
	Size     int64  `json:"size"`
	Result   string `json:"result"` // imported, removed, failed
	Error    string `json:"error,omitempty"`
	Cached   bool   `json:"cached"`
	RemoteS  int64  `json:"remoteSeconds"`
	LocalS   int64  `json:"localSeconds"`
	EndedAt  int64  `json:"endedAt"`
}

// List returns every item, first in queue first.
func (e *Engine) List() []View {
	e.mu.Lock()
	defer e.mu.Unlock()
	items := slices.SortedFunc(maps.Values(e.items), byPriority)
	out := make([]View, len(items))
	for i, it := range items {
		out[i] = e.view(it)
	}
	return out
}

// Item returns one item.
func (e *Engine) Item(hash string) (View, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	it := e.items[strings.ToLower(hash)]
	if it == nil {
		return View{}, false
	}
	return e.view(it), true
}

// Change applies fn to an item and saves it.
func (e *Engine) change(hash string, fn func(*Item)) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	it := e.items[strings.ToLower(hash)]
	if it == nil {
		return ErrNotFound
	}
	fn(it)
	e.save(it)
	return nil
}

// SetPaused pauses or resumes an item. A paused item keeps its partial files.
func (e *Engine) SetPaused(hash string, paused bool) error {
	var gids []string
	err := e.change(hash, func(it *Item) {
		if it.Phase == Done || it.Paused == paused {
			return
		}
		it.Paused = paused
		it.advancedAt = time.Now()
		for _, f := range it.Files {
			f.speed = 0
			if f.gid != "" {
				gids = append(gids, f.gid)
			}
		}
	})
	for _, g := range gids {
		if paused {
			e.Aria.Pause(e.ctx, g)
		} else {
			e.Aria.Resume(e.ctx, g)
		}
	}
	kick(e.kickSubmit)
	return err
}

// Retry starts a failed or waiting item again, keeping what was downloaded.
func (e *Engine) Retry(hash string) error {
	err := e.change(hash, func(it *Item) {
		it.nextTry, it.attempts, it.resubmits, it.missing = time.Time{}, 0, 0, 0
		for _, f := range it.Files {
			f.retries, f.next = 0, time.Time{}
		}
		if it.Phase != Failed {
			return
		}
		local := it.ErrorKind == FailLocal && it.RemoteID != ""
		it.Error, it.ErrorKind, it.Reported, it.Paused = "", "", false, false
		it.advancedAt = time.Now()
		switch {
		case local && it.remoteReady():
			it.Phase = Local
		case local:
			it.Phase = Remote
		default:
			// A new submission plans the files again, with the current rules.
			it.Phase, it.Files = Pending, nil
		}
	})
	e.mu.Lock()
	e.nextPoll = time.Time{}
	e.mu.Unlock()
	kick(e.kickSubmit)
	kick(e.kickRemote)
	return err
}

// RetryAll wakes up everything that waits, for example after a new API key.
func (e *Engine) RetryAll() {
	e.mu.Lock()
	for _, it := range e.items {
		if it.Phase == Pending {
			it.nextTry, it.attempts = time.Time{}, 0
		}
	}
	e.nextPoll, e.pollFails = time.Time{}, 0
	e.mu.Unlock()
	kick(e.kickSubmit)
	kick(e.kickRemote)
}

// SetPriority moves an item to the top or the bottom of the queue.
func (e *Engine) SetPriority(hash string, top bool) error {
	var lo, hi int64
	for i, v := range e.List() {
		if i == 0 || v.Priority < lo {
			lo = v.Priority
		}
		if i == 0 || v.Priority > hi {
			hi = v.Priority
		}
	}
	return e.change(hash, func(it *Item) {
		if top {
			it.Priority = lo - 1
		} else {
			it.Priority = hi + 1
		}
	})
}

// SetCategory changes the category. Finished files stay where they are, as
// with qBittorrent's manual mode.
func (e *Engine) SetCategory(hash, category string) error {
	return e.change(hash, func(it *Item) {
		it.Category = category
		if category != "" {
			e.addCategory(category)
		}
	})
}

// SetTags adds or removes tags.
func (e *Engine) SetTags(hash string, tags []string, add bool) error {
	return e.change(hash, func(it *Item) {
		for _, t := range tags {
			has := slices.Contains(it.Tags, t)
			switch {
			case add && !has:
				it.Tags = append(it.Tags, t)
			case !add && has:
				it.Tags = slices.DeleteFunc(it.Tags, func(x string) bool { return x == t })
			}
		}
		if !add && len(tags) == 0 {
			it.Tags = nil
		}
	})
}

func (e *Engine) addCategory(name string) {
	// Radarr and Sonarr warn as long as they do not see this folder.
	if err := os.MkdirAll(e.CategoryPath(name), 0o777); err != nil {
		slog.Warn("création du dossier de catégorie impossible", "err", err)
	}
	if !e.categories[name] {
		e.categories[name] = true
		e.db.PutMeta("categories", slices.Sorted(maps.Keys(e.categories)))
	}
}

// AddCategory creates a category.
func (e *Engine) AddCategory(name string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.addCategory(name)
}

// RemoveCategories deletes categories, not their downloads.
func (e *Engine) RemoveCategories(names []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, n := range names {
		delete(e.categories, n)
	}
	e.db.PutMeta("categories", slices.Sorted(maps.Keys(e.categories)))
}

// Categories returns the category names.
func (e *Engine) Categories() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Sorted(maps.Keys(e.categories))
}

// Delete removes an item, its partial files and, when deleteFiles is set, its
// finished files. It also deletes the torrent from the seedbox if Conveyarr
// added it and the settings allow it.
func (e *Engine) Delete(hash string, deleteFiles bool) error {
	hash = strings.ToLower(hash)
	set := e.Config.Get()
	e.mu.Lock()
	it := e.items[hash]
	if it == nil {
		e.mu.Unlock()
		return ErrNotFound
	}
	delete(e.items, hash)
	e.db.DeleteItem(hash)
	var gids []string
	for _, f := range it.Files {
		if f.gid != "" {
			gids = append(gids, f.gid)
			f.gid = ""
		}
	}
	e.releaseRemote(it, set)
	done, moving := it.Phase == Done, it.busy && it.Phase == Local
	final := filepath.Join(it.SavePath, it.Folder)
	rec := record(it)
	e.mu.Unlock()

	for _, g := range gids {
		e.Aria.Remove(e.ctx, g)
	}
	if !moving {
		os.RemoveAll(e.incompletePath(hash))
	}
	if done && deleteFiles && it.Folder != "" {
		if err := os.RemoveAll(final); err != nil {
			slog.Error("suppression impossible", "dossier", final, "err", err)
		}
	}
	slog.Info("supprimé", "nom", it.Name)

	e.wg.Go(func() {
		// Radarr/Sonarr delete a download once they have imported it: ask them,
		// so that the history tells an import from a removal.
		if inst, ok := set.InstanceFor(it.Category); ok && done && rec.Result == "removed" {
			ctx, cancel := context.WithTimeout(e.ctx, 10*time.Second)
			defer cancel()
			if ok, err := inst.Imported(ctx, hash, it.AddedAt); err == nil && ok {
				rec.Result = "imported"
			}
		}
		if err := e.db.AddHistory(rec); err != nil {
			slog.Error("historique non enregistré", "err", err)
		}
	})
	return nil
}

func record(it *Item) Record {
	total, _ := it.size()
	r := Record{Name: it.Name, Category: it.Category, Size: total, Cached: it.Cached, Error: it.Error, EndedAt: time.Now().Unix(), Result: "removed"}
	switch {
	case it.Imported:
		r.Result = "imported"
	case it.Phase == Failed:
		r.Result = "failed"
	}
	if !it.RemoteDoneAt.IsZero() {
		r.RemoteS = int64(it.RemoteDoneAt.Sub(it.AddedAt).Seconds())
	}
	if !it.DoneAt.IsZero() && !it.LocalStartAt.IsZero() {
		r.LocalS = max(1, int64(it.DoneAt.Sub(it.LocalStartAt).Seconds()))
	}
	return r
}

// Status is the health summary shown in the interface.
type Status struct {
	DebridError string `json:"debridError"`
	AriaReady   bool   `json:"ariaReady"`
	DiskFree    int64  `json:"diskFree"`
	DiskTotal   int64  `json:"diskTotal"`
}

// Status returns the health summary.
func (e *Engine) Status() Status {
	free, total := diskSpace(e.root)
	e.mu.Lock()
	defer e.mu.Unlock()
	return Status{DebridError: e.debridErr, AriaReady: e.Aria.Ready(), DiskFree: free, DiskTotal: total}
}

// arrTick tells Radarr/Sonarr about finished and failed downloads, and follows
// the imports.
func (e *Engine) arrTick() {
	set := e.Config.Get()
	type job struct {
		it          *Item
		hash        string
		done, fresh bool
	}
	jobs := map[string][]job{}
	insts := map[string]arr.Instance{}
	e.mu.Lock()
	for _, it := range e.items {
		inst, ok := set.InstanceFor(it.Category)
		if !ok {
			continue
		}
		bad := it.Phase == Failed && badRelease(it.ErrorKind) && set.AutoBlocklist && !it.Reported
		if (it.Phase == Done && !it.Imported) || bad {
			insts[inst.ID] = inst
			jobs[inst.ID] = append(jobs[inst.ID], job{it, it.Hash, it.Phase == Done, it.arrCheckedAt.IsZero()})
			it.arrCheckedAt = time.Now()
		}
	}
	e.mu.Unlock()

	for id, inst := range insts {
		ctx, cancel := context.WithTimeout(e.ctx, 60*time.Second)
		if slices.ContainsFunc(jobs[id], func(j job) bool { return j.fresh }) {
			_ = inst.Refresh(ctx) // an unreachable application is reported below
		}
		queue, err := inst.Queue(ctx)
		if err != nil {
			if !e.arrDown[id] {
				slog.Warn("application injoignable, les imports attendent", "app", inst.Name, "err", err)
			}
			e.arrDown[id] = true
			cancel()
			continue
		}
		if e.arrDown[id] {
			delete(e.arrDown, id)
			slog.Info("application de nouveau joignable", "app", inst.Name)
		}
		for _, j := range jobs[id] {
			q, queued := queue[j.hash]
			if j.done {
				imported := false
				if !queued {
					imported, _ = inst.Imported(ctx, j.hash, j.it.AddedAt)
				}
				e.mu.Lock()
				j.it.arrState, j.it.arrReasons = q.State, q.Reasons()
				if imported || q.State == "imported" {
					j.it.Imported, j.it.arrState = true, "imported"
					e.releaseRemote(j.it, set) // the application may keep the download
					slog.Info("importé", "nom", j.it.Name, "app", inst.Name)
				}
				e.save(j.it)
				e.mu.Unlock()
				continue
			}
			e.reportBad(ctx, inst, j.it, q, queued)
		}
		cancel()
	}
}

// reportBad blocklists a release that cannot work. qBittorrent's API has no
// state that makes Radarr/Sonarr do it by themselves.
func (e *Engine) reportBad(ctx context.Context, inst arr.Instance, it *Item, q arr.QueueItem, queued bool) {
	if queued {
		if err := inst.Blocklist(ctx, q.ID); err != nil {
			slog.Warn("mise en liste noire impossible", "nom", it.Name, "app", inst.Name, "err", err)
			queued = false
		} else {
			slog.Info("release mise en liste noire, nouvelle recherche lancée", "nom", it.Name, "app", inst.Name)
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if it.attempts++; queued || it.attempts >= 10 {
		it.Reported = true
		e.save(it)
	} else {
		it.arrCheckedAt = time.Time{} // refresh again next time
	}
}
