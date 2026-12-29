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
	"sync"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/arr"
)

// Record describes a transfer when it leaves the queue.
type Record struct {
	Source         string `json:"source,omitempty"`
	Name           string `json:"name"`
	Category       string `json:"category"`
	Provider       string `json:"provider,omitempty"`
	App            string `json:"app,omitempty"`
	Size           int64  `json:"size"`
	Result         string `json:"result"` // imported, removed, failed, unverified
	Error          string `json:"error,omitempty"`
	Cached         bool   `json:"cached"`
	DeleteFiles    *bool  `json:"deleteFiles,omitempty"`
	ElapsedSeconds int64  `json:"elapsedSeconds,omitempty"`
	EndedAt        int64  `json:"endedAt"`

	ID               uint64        `json:"id,omitempty"`
	Import           *importSource `json:"import,omitempty"`
	Replacement      string        `json:"replacement,omitempty"`
	ReplacementError string        `json:"replacementError,omitempty"`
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
	if e.deleting[it.Hash] {
		return errors.New("signalement en cours, réessaie dans un instant")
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
	it.Tried = nil
	it.noURLSince = time.Time{}
	it.nextTry, it.attempts, it.Resubmits, it.missing = time.Time{}, 0, 0, 0
	for _, f := range it.Files {
		f.retries, f.next, f.sizeRetried = 0, time.Time{}, false
		if it.RemoteID != "" && f.GID == "" {
			f.url = ""
		}
	}
	if it.Phase != Failed {
		return
	}
	it.RetriedAt = time.Now()
	it.arrCheckedAt, it.arrState, it.arrReasons, it.arrError = time.Time{}, "", nil, ""
	replan := it.ErrorKind == FailNoFiles || it.ErrorKind == FailExcluded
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
			it.Incomplete = true // replan even if the file IDs have not changed
		}
	}
}

func (e *Engine) wakeRetry() {
	e.mu.Lock()
	e.pollSoon()
	e.mu.Unlock()
	kick(e.kickSubmit)
	kick(e.kickRemote)
}

func (e *Engine) pollSoon() {
	for _, b := range e.boxes {
		b.activity.soon()
		b.list.soon()
	}
}

// RetryAll wakes up everything that waits, for example after a new API key.
func (e *Engine) RetryAll() {
	e.mu.Lock()
	for _, it := range e.items {
		if it.Phase == Pending {
			it.nextTry, it.attempts = time.Time{}, 0
		}
	}
	for _, b := range e.boxes {
		b.activity, b.list = poll{}, poll{}
	}
	e.mu.Unlock()
	kick(e.kickSubmit)
	kick(e.kickRemote)
}

// SetPriority moves an item to the top or the bottom of the queue.
func (e *Engine) SetPriority(hash string, top bool) error {
	return e.change(hash, func(it *Item) {
		lo, hi := it.Priority, it.Priority
		for _, v := range e.items {
			lo, hi = min(lo, v.Priority), max(hi, v.Priority)
		}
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
	if it.Source == "" {
		if err := e.ignoreFetch(hash, it.HashV2, accountKey(it.Account, it.RemoteID)); err != nil {
			e.mu.Unlock()
			return err
		}
	}
	if it.Private || it.SeedMinutes > 0 {
		if err := e.db.PutMeta("sharing:"+hash, sharing{it.Private, it.SeedMinutes}); err != nil {
			e.mu.Unlock()
			return err
		}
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
	reporting := e.deleting[hash] // reportBad keeps the reservation until the application replies
	e.deleting[hash] = true
	delete(e.items, hash)
	active := slices.Clone(it.Stopping)
	for _, f := range it.Files {
		if f.GID != "" {
			active = append(active, f.GID)
		}
	}
	inst, tracked := it.importer(set)
	rec := record(it, tracked)
	// A link was not grabbed by the application, which cannot replace it.
	if tracked && it.Source != Web && inst.SupportsActions() && (rec.Result == "imported" || rec.Result == "unverified") {
		rec.Import = &importSource{AppID: inst.ID, Hash: hash, Added: it.AddedAt}
	}
	rec.Provider, rec.App = e.origin(it)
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
	if !reporting {
		delete(e.deleting, hash)
	}
	if it.Phase != Done && it.RemoteDoneAt.IsZero() {
		it.Plan = Plan{} // for a torrent that would have been complete
	}
	queue := withRemoval(e.removals, removalFor(it, e.Config.Get()))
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

	if rec.Result == "unverified" {
		e.wg.Go(func() {
			ctx, cancel := context.WithTimeout(e.ctx, 10*time.Second)
			defer cancel()
			queue, err := inst.Queue(ctx)
			if err != nil {
				return
			}
			imported, err := checkImport(ctx, inst, hash, it.AddedAt, queue, true)
			if err != nil {
				return
			}
			rec.Result = "removed"
			if imported {
				rec.Result = "imported"
			}
			if err := e.db.UpdateHistory(seq, rec); err != nil {
				slog.Error("historique non mis à jour", "err", err)
			}
		})
	}
	return nil
}

func record(it *Item, tracked bool) Record {
	total, _ := it.size()
	r := Record{Source: it.Source, Name: it.Name, Category: it.Category, Size: total, Cached: it.Cached, Error: it.Error, EndedAt: time.Now().Unix(), Result: "removed", DeleteFiles: it.Removing}
	switch {
	case it.Imported:
		r.Result = "imported"
	case it.Phase == Failed:
		r.Result = "failed"
	case tracked && it.Phase == Done:
		// Commit this before the asynchronous check, including on shutdown.
		r.Result = "unverified"
	}
	if !it.AddedAt.IsZero() && it.DoneAt.After(it.AddedAt) {
		r.ElapsedSeconds = max(1, int64(it.DoneAt.Sub(it.AddedAt).Seconds()))
	}
	return r
}

// Status is the health summary shown in the interface.
type Status struct {
	Debrids   []DebridStatus `json:"debrids"` // the main one first
	AriaReady bool           `json:"ariaReady"`
	DiskFree  int64          `json:"diskFree"`
	DiskTotal int64          `json:"diskTotal"`
}

// Status returns the health summary.
func (e *Engine) Status() Status {
	free, total := e.downloadSpace()
	e.mu.Lock()
	defer e.mu.Unlock()
	s := Status{Debrids: []DebridStatus{}, AriaReady: e.Aria.Ready(), DiskFree: free, DiskTotal: total}
	for _, b := range e.boxesFor("") {
		s.Debrids = append(s.Debrids, DebridStatus{ID: b.dl.ID(), Error: b.err, Full: b.full(), NoSharing: !b.canShare()})
	}
	return s
}

// AppFolder prepares the actual destination, including any disambiguating suffix.
func (e *Engine) AppFolder(category string) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.addCategory(category); err != nil {
		return "", err
	}
	return e.categoryPath(category), nil
}

// The application may change the category just before removing the download.
func (it *Item) importer(set Settings) (arr.Instance, bool) {
	for _, inst := range set.Arrs {
		if inst.ID == it.AppID && inst.Imports() {
			return inst, true
		}
	}
	return set.InstanceFor(it.Category) // removed, then maybe added again
}

// The applications see a link as a torrent.
func (it *Item) protocol() string {
	if it.Source == Usenet {
		return Usenet
	}
	return "torrent"
}

type arrJob struct {
	it                   *Item
	category, failure    string
	added, done, checked time.Time
}

// A retry can already have failed again while we were reading the queue.
func (e *Engine) current(j arrJob, inst arr.Instance, set Settings) bool {
	it := j.it
	owner, ok := it.importer(set)
	if !ok || owner != inst || e.items[it.Hash] != it || it.Removing != nil || it.Category != j.category || it.attemptStart() != j.added {
		return false
	}
	if j.failure != "" {
		return it.Phase == Failed && it.ErrorKind == j.failure && !it.Reported && set.AutoBlocklist && it.Category == inst.Category
	}
	return it.Phase == Done && it.DoneAt == j.done && !it.Imported
}

// arrTick follows applications independently. No network calls under e.mu.
func (e *Engine) arrTick() {
	set := e.Config.Get()
	jobs := map[arr.Instance][]arrJob{}
	e.mu.Lock()
	for _, it := range e.items {
		inst, ok := it.importer(set)
		if !ok || it.Removing != nil || it.KeepID != "" {
			continue
		}
		bad := it.Phase == Failed && badRelease(it.ErrorKind) && set.AutoBlocklist && !it.Reported
		if bad && time.Since(it.arrCheckedAt) < time.Minute {
			continue
		}
		if bad || it.Phase == Done && !it.Imported {
			jobs[inst] = append(jobs[inst], arrJob{it, it.Category, it.ErrorKind, it.attemptStart(), it.DoneAt, it.arrCheckedAt})
		}
	}
	e.mu.Unlock()
	var wg sync.WaitGroup
	for inst, list := range jobs {
		wg.Go(func() { e.checkApp(inst, list, set) })
	}
	wg.Wait()
}

func (e *Engine) checkApp(inst arr.Instance, jobs []arrJob, set Settings) {
	ctx, cancel := context.WithTimeout(e.ctx, 15*time.Second)
	defer cancel()
	var refreshErr error
	if slices.ContainsFunc(jobs, func(j arrJob) bool { return j.checked.IsZero() }) {
		if refreshErr = inst.Refresh(ctx); refreshErr != nil {
			slog.Warn("actualisation de la file impossible", "app", inst.Name, "err", refreshErr)
		}
	}
	queue, err := inst.Queue(ctx)
	e.mu.Lock()
	if err != nil {
		if since, down := e.arrDown[inst.ID]; !down {
			slog.Warn("file inaccessible, les imports attendent", "app", inst.Name, "err", err)
			e.arrDown[inst.ID] = time.Now()
		} else if time.Since(since) > 5*time.Minute { // it may only restart
			e.tellOnce("down:"+inst.ID, 20*time.Hour, AlertProblem, inst.Name+" ne répond plus, les imports attendent")
		}
		current := e.Config.Get()
		for _, j := range jobs {
			if e.current(j, inst, current) {
				j.it.arrError = "File de " + inst.Name + " inaccessible. Nouvel essai automatique."
			}
		}
		e.mu.Unlock()
		return
	}
	if _, down := e.arrDown[inst.ID]; down {
		delete(e.arrDown, inst.ID)
		slog.Info("application de nouveau joignable", "app", inst.Name)
	}
	e.mu.Unlock()

	// Reports take priority over history, with a separate time budget.
	var imports []arrJob
	clients := map[string]string{}
	for _, j := range jobs {
		q := queue[j.it.Hash]
		protocol := j.it.protocol()
		if _, checked := clients[protocol]; !checked && q.ID > 0 && (j.failure != "" || inst.SupportsActions() && blocked(q)) {
			_, client, connected, err := clientStatus(ctx, inst, set.PublicURL, protocol)
			clients[protocol] = ""
			if err != nil {
				slog.Warn("client impossible à vérifier", "app", inst.Name)
			} else if connected {
				clients[protocol] = client
			}
		}
		if j.failure == "" {
			imports = append(imports, j)
			continue
		}
		e.reportBad(inst, j, q, q.Reportable(clients[protocol], protocol, j.it.AddedAt), set.PublicURL)
	}
	if len(imports) == 0 {
		return
	}

	// Start with the items that have waited longest if history is slow.
	slices.SortFunc(imports, func(a, b arrJob) int { return a.checked.Compare(b.checked) })
	history, stop := context.WithTimeout(e.ctx, 20*time.Second)
	defer stop()
	var wg sync.WaitGroup
	for part := range min(2, len(imports)) {
		wg.Go(func() {
			for n := part; n < len(imports) && history.Err() == nil; n += 2 {
				j := imports[n]
				q, queued := queue[j.it.Hash]
				imported, err := checkImport(history, inst, j.it.Hash, j.it.AddedAt, queue, false)
				if refreshErr != nil && !queued && !imported && err == nil {
					err = refreshErr
				}
				e.updateImport(inst, j, q, imported, err)
				if inst.SupportsActions() && !imported {
					protocol := j.it.protocol()
					e.followBlocked(inst, j, blocked(q) && q.Reportable(clients[protocol], protocol, j.it.AddedAt))
				}
			}
		})
	}
	wg.Wait()
}

func checkImport(ctx context.Context, inst arr.Instance, hash string, added time.Time, queue map[string]arr.QueueItem, removed bool) (bool, error) {
	// During a removal callback the queue can still show the import in progress.
	if q, queued := queue[hash]; queued && (!removed || q.State == "importBlocked" || q.State == "imported") {
		return q.State == "imported" && q.Fresh(added), nil
	}
	return inst.Imported(ctx, hash, added)
}

func (e *Engine) updateImport(inst arr.Instance, j arrJob, q arr.QueueItem, imported bool, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	set := e.Config.Get()
	if !e.current(j, inst, set) {
		return
	}
	it := j.it
	it.arrCheckedAt = time.Now()
	if err != nil {
		it.arrError = "Import impossible à vérifier dans " + inst.Name + ". Nouvel essai automatique."
		if errors.Is(err, arr.ErrPartial) {
			it.arrError = err.Error()
		}
		return
	}
	it.arrError = ""
	it.arrState, it.arrReasons = q.State, q.Reasons()
	if imported {
		it.Imported, it.arrState = true, "imported"
		e.releaseRemote(it, set)
		slog.Info("importé", "nom", it.Name, "app", inst.Name)
		e.tellStep(AlertImported, it)
	} else if it.lost && q.State != "importing" && q.State != "importBlocked" {
		if it.lost = !it.present(); it.lost {
			e.filesLost(it)
		}
	} else {
		return
	}
	e.save(it)
}

// The application calls back into Delete. Reserve the hash against retries
// and additions, without holding the engine lock during the request.
func (e *Engine) reportBad(inst arr.Instance, j arrJob, q arr.QueueItem, ours bool, publicURL string) {
	e.mu.Lock()
	it := j.it
	set := e.Config.Get()
	if !e.current(j, inst, set) || e.deleting[it.Hash] || set.PublicURL != publicURL {
		e.mu.Unlock()
		return
	}
	it.arrCheckedAt = time.Now()
	if !ours || q.State != "" && q.State != "downloading" {
		if j.checked.IsZero() {
			slog.Info("échec non signalé, ce téléchargement n’est pas suivi par le client de Conveyarr", "app", inst.Name, "nom", it.Name)
		}
		e.mu.Unlock()
		return
	}
	e.deleting[it.Hash] = true
	e.mu.Unlock()

	ctx, cancel := context.WithTimeout(e.ctx, 15*time.Second)
	defer cancel()
	err := inst.Blocklist(ctx, q.ID)
	it.diskMu.Lock() // wait for any concurrent Delete to finish
	defer it.diskMu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.deleting, it.Hash)
	if err != nil {
		slog.Warn("mise en liste noire impossible, nouvel essai prévu", "nom", it.Name, "app", inst.Name, "err", err)
		return
	}
	slog.Info("demande de mise en liste noire transmise", "nom", it.Name, "app", inst.Name)
	if !e.current(j, inst, e.Config.Get()) {
		return
	}
	it.Reported = true
	if e.save(it) != nil {
		it.Reported = false
	}
}
