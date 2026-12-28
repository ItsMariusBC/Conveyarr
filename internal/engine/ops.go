package engine

import (
	"context"
	"errors"
	"fmt"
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
	if it.Removing != nil {
		return errors.New("suppression à reprendre")
	}
	fn(it)
	return e.save(it)
}

// SetPaused pauses or resumes an item. A paused item keeps its partial files.
func (e *Engine) SetPaused(hash string, paused bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	it := e.items[strings.ToLower(hash)]
	if it == nil {
		return ErrNotFound
	}
	if it.Removing != nil {
		return errors.New("suppression à reprendre")
	}
	if it.Phase == Done {
		return nil
	}
	before := it.Paused
	it.Paused = paused
	if err := e.save(it); err != nil {
		it.Paused = before
		return err
	}
	if paused != before {
		it.advancedAt, it.noURLSince = time.Now(), time.Time{}
		it.remoteSpeed, it.peers = 0, 0
		for _, f := range it.Files {
			f.pauseTries = 0
		}
	}
	// The local loop checks space before resuming and follows the actual state.
	kick(e.kickLocal)
	kick(e.kickSubmit)
	return nil
}

// Retry starts a failed or waiting item again, keeping what was downloaded.
func (e *Engine) Retry(hash string) error {
	err := e.change(hash, retry)
	e.wakeRetry()
	return err
}

func retry(it *Item) {
	it.noURLSince = time.Time{}
	it.nextTry, it.attempts, it.resubmits, it.missing = time.Time{}, 0, 0, 0
	for _, f := range it.Files {
		f.retries, f.next, f.sizeRetried = 0, time.Time{}, false
	}
	if it.Phase != Failed {
		return
	}
	replan := it.ErrorKind == FailNoFiles
	local := it.ErrorKind == FailLocal && it.RemoteID != ""
	it.Error, it.ErrorKind, it.Reported, it.Paused = "", "", false, false
	it.advancedAt = time.Now()
	switch {
	case local && it.remoteReady():
		it.Phase = Local
	case local:
		it.Phase = Remote
	default:
		it.Phase = Pending
		if replan {
			it.Files = nil // apply the current filters
		}
	}
}

func (e *Engine) wakeRetry() {
	e.mu.Lock()
	e.nextPoll = time.Time{}
	e.mu.Unlock()
	kick(e.kickSubmit)
	kick(e.kickRemote)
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
	e.mu.Lock()
	defer e.mu.Unlock()
	it := e.items[strings.ToLower(hash)]
	if it == nil {
		return ErrNotFound
	}
	if it.Removing != nil {
		return errors.New("suppression à reprendre")
	}
	if err := e.addCategory(category); err != nil {
		return err
	}
	old := it.Category
	it.Category = category
	if err := e.save(it); err != nil {
		it.Category = old
		return err
	}
	return nil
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

func (e *Engine) freeCategoryDir(name string) string {
	base := CleanName(strings.TrimLeft(name, "."))
	for n := 1; ; n++ {
		dir := base
		if n > 1 {
			dir = withSuffix(base, fmt.Sprintf(" [%d]", n))
		}
		st, _ := os.Lstat(filepath.Join(e.root, dir))
		taken := func(other string) bool {
			if strings.EqualFold(dir, other) {
				return true
			}
			if st != nil {
				o, err := os.Lstat(filepath.Join(e.root, other))
				return err == nil && os.SameFile(st, o)
			}
			return false
		}
		used := taken(incompleteDir) || (st != nil && !st.IsDir())
		for _, other := range e.categories {
			used = used || taken(other)
		}
		for _, it := range e.items {
			used = used || (it.SavePath == e.root && it.Folder != "" && taken(it.Folder))
		}
		if !used {
			return dir
		}
	}
}

func (e *Engine) addCategory(name string) error {
	if name == "" {
		return nil
	}
	dir := e.categories[name]
	if dir == "" {
		if strings.ContainsAny(name, "\\\r\n") || strings.Contains(name, "//") || strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") {
			return &RejectError{Msg: "nom de catégorie invalide"}
		}
		dir = e.freeCategoryDir(name)
	}
	// Radarr and Sonarr warn as long as they do not see this folder.
	dst := filepath.Join(e.root, dir)
	if err := os.MkdirAll(dst, 0o777); err != nil {
		return err
	}
	if st, err := os.Lstat(dst); err != nil || !st.IsDir() {
		return fmt.Errorf("dossier de catégorie remplacé : %s", dst)
	}
	if e.categories[name] == "" {
		e.categories[name] = dir
		if err := e.db.PutMeta("categoryDirs", e.categories); err != nil {
			delete(e.categories, name)
			return err
		}
	}
	return nil
}

// AddCategory creates a category.
func (e *Engine) AddCategory(name string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	err := e.addCategory(name)
	if err != nil {
		slog.Error("création de catégorie impossible", "err", err)
	}
	return err
}

// RemoveCategories keeps the category while an application may still need it.
func (e *Engine) RemoveCategories(names []string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	remaining := maps.Clone(e.categories)
	for _, n := range names {
		delete(remaining, n)
	}
	for _, it := range e.items {
		if e.categories[it.Category] != "" && remaining[it.Category] == "" {
			return fmt.Errorf("la catégorie « %s » est encore utilisée", it.Category)
		}
	}
	if err := e.db.PutMeta("categoryDirs", remaining); err != nil {
		return err
	}
	e.categories = remaining
	return nil
}

// Categories returns the category names.
func (e *Engine) Categories() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Sorted(maps.Keys(e.categories))
}

// Delete records the user's choice before stopping downloads or removing data.
// A failed cleanup stays in the queue and can be retried after a restart.
func (e *Engine) Delete(hash string, deleteFiles bool) error {
	return e.deleteItem(e.item(strings.ToLower(hash)), deleteFiles)
}

func (e *Engine) deleteItem(it *Item, deleteFiles bool) error {
	if it == nil {
		return ErrNotFound
	}
	hash := it.Hash
	it.diskMu.Lock()
	defer it.diskMu.Unlock()
	set := e.Config.Get()
	e.mu.Lock()
	if e.items[hash] != it {
		e.mu.Unlock()
		return ErrNotFound
	}
	if it.Removing == nil || *it.Removing != deleteFiles {
		previous := it.Removing
		it.Removing = &deleteFiles
		if err := e.save(it); err != nil {
			it.Removing = previous
			e.mu.Unlock()
			return err
		}
	}
	if e.ariaSession == "" && it.Phase != Done && !it.LocalStartAt.IsZero() {
		it.busy = true // syncAria will finish this removal
		e.mu.Unlock()
		return errors.New("suppression en attente du démarrage d’aria2")
	}
	e.deleting[hash] = true
	delete(e.items, hash)
	active := slices.Clone(it.Stopping)
	for _, f := range it.Files {
		if f.GID != "" {
			active = append(active, f.GID)
		}
	}
	done, rec := it.Phase == Done, record(it)
	e.mu.Unlock()

	var err error
	for _, g := range active {
		err = errors.Join(err, e.Aria.Remove(e.ctx, g))
	}
	if err == nil {
		err = e.deleteFiles(it, *it.Removing)
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.deleting, hash)
	queue := e.removals
	if r := removalFor(it, set); r.ID != "" && !slices.ContainsFunc(queue, func(o removal) bool { return o.ID == r.ID }) {
		queue = append(queue, r)
	}
	var seq uint64
	if err == nil {
		seq, err = e.db.FinishRemoval(hash, queue, rec)
	}
	if err != nil {
		e.items[hash] = it
		it.setFailed(FailLocal, "suppression à reprendre : "+err.Error())
		slog.Error("suppression à reprendre", "nom", it.Name, "err", err)
		return errors.Join(err, e.save(it))
	}
	e.removals = queue
	kick(e.kickRemote)
	slog.Info("retiré de la file", "nom", it.Name)

	if inst, ok := set.InstanceFor(it.Category); ok && done && rec.Result == "removed" {
		e.wg.Go(func() {
			ctx, cancel := context.WithTimeout(e.ctx, 10*time.Second)
			defer cancel()
			if ok, err := inst.Imported(ctx, hash, it.AddedAt); err == nil && ok {
				rec.Result = "imported"
				if err := e.db.UpdateHistory(seq, rec); err != nil {
					slog.Error("historique non mis à jour", "err", err)
				}
			}
		})
	}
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
	free, total := e.downloadSpace()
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
				var unknown error
				if !queued {
					imported, unknown = inst.Imported(ctx, j.hash, j.it.AddedAt)
				}
				e.mu.Lock()
				j.it.arrState, j.it.arrReasons = q.State, q.Reasons()
				if imported || q.State == "imported" {
					j.it.Imported, j.it.arrState = true, "imported"
					e.releaseRemote(j.it, set) // the application may keep the download
					slog.Info("importé", "nom", j.it.Name, "app", inst.Name)
				} else if j.it.lost && unknown == nil && q.State != "importing" {
					if j.it.lost = !j.it.present(); j.it.lost {
						e.filesLost(j.it)
					}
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
