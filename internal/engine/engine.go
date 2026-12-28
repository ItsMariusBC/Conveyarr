// Package engine moves torrents from Debrid-Link to the local disk, then hands
// them to Radarr and Sonarr.
package engine

import (
	"cmp"
	"context"
	"encoding/json"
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

	"github.com/ItsMariusBC/Conveyarr/internal/aria2"
	"github.com/ItsMariusBC/Conveyarr/internal/debridlink"
	"github.com/ItsMariusBC/Conveyarr/internal/store"
	"github.com/ItsMariusBC/Conveyarr/internal/torrent"
)

const incompleteDir = ".incomplete"

// Engine owns every item. All fields of items are guarded by mu.
type Engine struct {
	Config *Config
	Debrid *debridlink.Client
	Aria   *aria2.Client

	db   *store.Store
	root string
	ctx  context.Context
	wg   sync.WaitGroup

	mu         sync.Mutex
	items      map[string]*Item
	deleting   map[string]bool
	categories map[string]string
	removals   []removal // remote torrents left to delete
	rejected   map[string]rejection
	arrDown    map[string]bool // only used by arrTick
	debridErr  string
	nextPoll   time.Time
	pollFails  int

	ariaSession string
	publishing  bool

	nextRemoval time.Time // after a failed deletion

	// seedbox is what the account held shortly before the last additions. It
	// tells the torrents that Conveyarr added from those of the user.
	seedboxMu sync.Mutex
	seedbox   map[string]string
	seedboxAt time.Time

	kickSubmit, kickRemote, kickLocal, kickArr chan struct{}
}

// RejectError means that the torrent will never work, so the caller should
// try another release.
type RejectError struct {
	Msg string
	// keep is how long the refusal stays valid without asking again.
	keep time.Duration
}

type rejection struct {
	err   *RejectError
	until time.Time
}

// removal is a torrent to delete from the seedbox, not before After.
type removal struct {
	ID    string    `json:"id"`
	After time.Time `json:"after,omitzero"`
}

func (e *RejectError) Error() string { return e.Msg }

// ErrInvalidTorrent distinguishes an unreadable file from a release refusal.
var ErrInvalidTorrent = errors.New("fichier .torrent illisible")

// ErrNotFound means that no item has the given hash.
var ErrNotFound = errors.New("torrent inconnu")

// New loads the saved state.
func New(db *store.Store, cfg *Config, dl *debridlink.Client, aria *aria2.Client, root string) (*Engine, error) {
	e := &Engine{
		Config: cfg, Debrid: dl, Aria: aria, db: db, root: root,
		items: map[string]*Item{}, deleting: map[string]bool{}, categories: map[string]string{}, rejected: map[string]rejection{}, arrDown: map[string]bool{},
		kickSubmit: make(chan struct{}, 1), kickRemote: make(chan struct{}, 1), kickLocal: make(chan struct{}, 1), kickArr: make(chan struct{}, 1),
	}
	var cats []string
	if found, err := db.GetMeta("categoryDirs", &e.categories); err != nil {
		return nil, err
	} else if !found {
		if _, err := db.GetMeta("categories", &cats); err != nil {
			return nil, err
		}
	}
	for _, dir := range e.categories {
		if !filepath.IsLocal(dir) || filepath.Base(dir) != dir || dir == "." || strings.EqualFold(dir, incompleteDir) {
			return nil, fmt.Errorf("dossier de catégorie invalide : %s", dir)
		}
	}
	if _, err := db.GetMeta("removalQueue", &e.removals); err != nil {
		return nil, err
	}
	var old []string // the format of the first versions
	if _, err := db.GetMeta("removals", &old); err != nil {
		return nil, err
	}
	if len(old) > 0 {
		for _, id := range old {
			if !slices.ContainsFunc(e.removals, func(r removal) bool { return r.ID == id }) {
				e.removals = append(e.removals, removal{ID: id})
			}
		}
		if err := db.MigrateRemovals(e.removals); err != nil {
			return nil, err
		}
	}
	set := cfg.Get()
	err := db.EachItem(func(hash string, raw []byte) error {
		it := &Item{}
		if err := json.Unmarshal(raw, it); err != nil {
			slog.Error("transfert illisible, ignoré", "empreinte", hash, "err", err)
			return nil
		}
		if h, err := torrent.NormalizeHash(hash); err != nil || h != hash || it.Hash != hash || !it.validPaths() {
			slog.Error("transfert invalide, ignoré", "empreinte", hash)
			return nil
		}
		if inst, ok := it.importer(set); ok {
			it.AppID = inst.ID
		}
		e.restoreFiles(it)
		e.items[hash] = it
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, name := range cats {
		e.categories[name] = e.freeCategoryDir(name)
	}
	if len(cats) != 0 {
		return e, db.PutMeta("categoryDirs", e.categories)
	}
	return e, nil
}

func (e *Engine) incompletePath(hash string) string {
	return filepath.Join(e.root, incompleteDir, hash)
}

func (e *Engine) partDir(it *Item) string {
	return e.incompletePath(cmp.Or(it.PartDir, it.Hash))
}

func (e *Engine) partPath(it *Item, f *File) string {
	return filepath.Join(e.partDir(it), filepath.FromSlash(f.Path))
}

// Root returns the download folder.
func (e *Engine) Root() string { return e.root }

// CategoryPath returns the folder that receives the downloads of a category.
func (e *Engine) CategoryPath(category string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.categoryPath(category)
}

func (e *Engine) categoryPath(category string) string {
	if category == "" {
		return e.root
	}
	if dir := e.categories[category]; dir != "" {
		return filepath.Join(e.root, dir)
	}
	return filepath.Join(e.root, CleanName(strings.TrimLeft(category, ".")))
}

func kick(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// Start runs the engine until ctx ends.
func (e *Engine) Start(ctx context.Context) {
	e.ctx = ctx
	for _, it := range e.items {
		if it.Removing != nil {
			if it.Phase != Done {
				it.busy = true // wait for the first aria2 purge
				continue
			}
			if err := e.Delete(it.Hash, *it.Removing); err != nil {
				slog.Error("retrait à reprendre", "nom", it.Name, "err", err)
			}
		}
	}
	e.cleanOrphans()
	for c := range e.categories {
		os.MkdirAll(e.CategoryPath(c), 0o777)
	}
	loop := func(every time.Duration, wake <-chan struct{}, fn func()) {
		e.wg.Go(func() {
			t := time.NewTicker(every)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
				case <-wake:
				}
				fn()
			}
		})
	}
	loop(time.Second, e.kickLocal, func() {
		if !e.Aria.Ready() {
			return
		}
		if err := e.syncAria(); err != nil {
			slog.Warn("préparation d’aria2 à reprendre", "err", err)
			return
		}
		e.localTick()
	})
	loop(3*time.Second, e.kickSubmit, e.submitTick)
	loop(2*time.Second, e.kickRemote, e.remoteTick)
	loop(15*time.Second, e.kickArr, e.arrTick)
}

// Wait blocks until every loop and aria2 have stopped.
func (e *Engine) Wait() {
	e.wg.Wait()
	e.Aria.Wait()
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, it := range e.items {
		if it.Phase == Remote || it.Phase == Local {
			e.save(it) // no worker can change the progress now
		}
	}
}

// A restored database may be older than the downloads.
func (e *Engine) cleanOrphans() {
	dirs, err := os.ReadDir(filepath.Join(e.root, incompleteDir))
	if err != nil && !os.IsNotExist(err) {
		slog.Warn("lecture des téléchargements en cours impossible", "err", err)
	}
	for _, d := range dirs {
		hash, _, _ := strings.Cut(d.Name(), "-")
		if it := e.items[hash]; it == nil || it.Phase == Done || filepath.Base(e.partDir(it)) != d.Name() {
			slog.Warn("dossier sans transfert actif conservé", "dossier", e.incompletePath(d.Name()))
		}
	}
}

func (e *Engine) save(it *Item) error {
	if e.items[it.Hash] != it {
		return ErrNotFound
	}
	if it.AppID == "" {
		if inst, ok := e.Config.Get().InstanceFor(it.Category); ok {
			it.AppID = inst.ID
		}
	}
	err := e.db.PutItem(it.Hash, it)
	if err != nil {
		slog.Error("sauvegarde impossible", "nom", it.Name, "err", err)
	}
	return err
}

// ResolveHash maps the v2 hash of a hybrid to the v1 key used by the apps.
func (e *Engine) ResolveHash(hash string) string {
	if len(hash) != 64 {
		return hash
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.resolveHash(strings.ToLower(hash))
}

func (e *Engine) resolveHash(hash string) string {
	if e.items[hash] == nil {
		for _, it := range e.items {
			if it.HashV2 == hash {
				return it.Hash
			}
		}
	}
	return hash
}

// AddRequest describes a torrent to add. Set Magnet or File.
type AddRequest struct {
	Magnet   string
	File     []byte
	Category string
	Tags     []string
	Paused   bool
	// Automatic requests come from Radarr and Sonarr, which may offer the same
	// refused release at every search.
	Automatic bool
}

// Add registers a torrent and submits it to Debrid-Link right away, so that a
// refusal reaches Radarr/Sonarr while they can still pick another release. A
// temporary problem is not an error: the torrent waits.
func (e *Engine) Add(r AddRequest) (string, error) {
	var meta torrent.Meta
	var err error
	if r.File != nil {
		meta, err = torrent.ParseFile(r.File)
		if err != nil {
			return "", fmt.Errorf("%w : %v", ErrInvalidTorrent, err)
		}
	} else {
		meta, err = torrent.ParseMagnet(r.Magnet)
	}
	if err != nil {
		return "", &RejectError{Msg: err.Error()}
	}
	if e.Config.Get().DebridKey == "" {
		return "", errors.New("clé API Debrid-Link non configurée")
	}

	e.mu.Lock()
	if meta.HashV2 != "" {
		key := e.resolveHash(meta.HashV2)
		if meta.Hash == meta.HashV2 {
			meta.Hash = key
		} else if key != meta.Hash && e.items[key] != nil {
			e.mu.Unlock()
			return "", &RejectError{Msg: "cette empreinte v2 est déjà associée à un autre transfert"}
		}
	}
	old := e.items[meta.Hash]
	if old != nil && old.adding != nil {
		done := old.adding
		e.mu.Unlock()
		<-done
		if old.addErr != nil {
			return "", old.addErr
		}
		e.mu.Lock()
		if e.items[meta.Hash] != old {
			e.mu.Unlock()
			return "", ErrNotFound
		}
	}
	if e.deleting[meta.Hash] || (old != nil && old.Removing != nil) {
		e.mu.Unlock()
		return "", errors.New("retrait en cours, réessaie après la suppression")
	}
	if old != nil {
		err := e.duplicate(old, r)
		e.mu.Unlock()
		if err != nil {
			return "", err
		}
		return meta.Hash, nil
	}
	if rejection, ok := e.rejected[meta.Hash]; ok {
		if r.Automatic && time.Now().Before(rejection.until) {
			e.mu.Unlock()
			return "", rejection.err
		}
		delete(e.rejected, meta.Hash)
	}
	if err := e.addCategory(r.Category); err != nil {
		e.mu.Unlock()
		return "", err
	}
	now := time.Now()
	it := &Item{
		Hash: meta.Hash, HashV2: meta.HashV2, Name: cmp.Or(meta.Name, meta.Hash), Category: r.Category, Manual: !r.Automatic, Tags: slices.Clone(r.Tags),
		Magnet: r.Magnet, Private: meta.Private, Phase: Pending, Paused: r.Paused,
		Priority: now.UnixMilli(), AddedAt: now, TotalSize: meta.Size, busy: !r.Paused,
	}
	if err := e.reservePart(it); err != nil {
		e.mu.Unlock()
		return "", err
	}
	if err := e.db.CreateItem(it.Hash, it, r.File); err != nil {
		removeEmpty(e.partDir(it))
		e.mu.Unlock()
		return "", err
	}
	e.items[it.Hash] = it
	if r.Paused {
		e.mu.Unlock()
		return it.Hash, nil
	}
	it.adding = make(chan struct{})
	e.mu.Unlock()

	err = e.submit(it)
	e.mu.Lock()
	defer e.mu.Unlock()
	defer func() {
		it.addErr = err
		close(it.adding)
		it.adding = nil
	}()
	if e.items[it.Hash] != it {
		err = ErrNotFound
		return "", err
	}
	if err == nil {
		return it.Hash, nil
	}
	reject, _ := errors.AsType[*RejectError](err)
	if reject != nil && len(it.Hash) == 64 {
		reject.Msg = "Torrent v2 refusé. " + reject.Msg
	}
	slog.Warn("torrent refusé", "nom", it.Name, "raison", err)
	if dbErr := e.db.DeleteItem(it.Hash); dbErr != nil {
		it.setFailed(FailRejected, err.Error())
		err = dbErr
		return "", err
	}
	delete(e.items, it.Hash)
	removeEmpty(e.partDir(it))
	if reject != nil && reject.keep > 0 {
		maps.DeleteFunc(e.rejected, func(_ string, r rejection) bool { return time.Now().After(r.until) })
		e.rejected[it.Hash] = rejection{reject, time.Now().Add(reject.keep)}
	}
	return "", err
}

// A manual download can be picked up by an application, but a second
// application must never take it away from the first.
func (e *Engine) duplicate(it *Item, r AddRequest) error {
	category, manual, imported, reported, app := it.Category, it.Manual, it.Imported, it.Reported, it.AppID
	again, paused, kind, msg, files := it.Phase == Failed, it.Paused, it.ErrorKind, it.Error, it.Files
	if r.Category != it.Category {
		set := e.Config.Get()
		owner, tracked := it.importer(set)
		next, _ := set.InstanceFor(r.Category)
		// Its own application may ask for it again after changing the category.
		if it.Category != "" && (!it.Manual || tracked) && !(tracked && owner == next) {
			return &RejectError{Msg: fmt.Sprintf("ce torrent est déjà suivi dans la catégorie « %s »", it.Category)}
		}
		if err := e.addCategory(r.Category); err != nil {
			return err
		}
		if !tracked || owner != next {
			it.Manual, it.Imported, it.Reported, it.AppID = !r.Automatic, false, false, ""
		}
		it.Category = r.Category
		it.arrState, it.arrReasons, it.arrCheckedAt = "", nil, time.Time{}
	} else if !again {
		return nil
	}
	if again { // keeps the files already downloaded
		retry(it)
		it.Paused = r.Paused
	}
	if err := e.save(it); err != nil {
		if again {
			it.setFailed(kind, msg)
		}
		it.Category, it.Manual, it.Imported, it.Reported, it.AppID, it.Paused, it.Files = category, manual, imported, reported, app, paused, files
		return err
	}
	if again {
		e.nextPoll = time.Time{}
	}
	kick(e.kickArr)
	kick(e.kickSubmit)
	kick(e.kickRemote)
	return nil
}

// submit sends an item, whose busy flag is set, to Debrid-Link. It only
// returns an error when the refusal is final.
func (e *Engine) submit(it *Item) error {
	set := e.Config.Get()
	e.mu.Lock()
	hash, magnet, name := it.Hash, it.Magnet, it.Name
	e.mu.Unlock()

	ctx, cancel := context.WithTimeout(e.ctx, 30*time.Second)
	defer cancel()
	before, listErr := e.seedboxBefore(ctx)
	var t debridlink.Torrent
	var err error
	if set.CachedOnly {
		// The API only accepts a bare hash when the torrent is cached.
		t, err = e.Debrid.AddURL(ctx, hash)
	} else if file := e.db.GetTorrent(hash); len(file) > 0 {
		t, err = e.Debrid.AddFile(ctx, CleanName(name)+".torrent", file)
	} else {
		t, err = e.Debrid.AddURL(ctx, magnet)
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	it.busy = false
	e.noteDebrid(err)
	if err == nil {
		// The creation date is no proof: adding a torrent that is already there
		// resets it. When in doubt, the torrent belongs to the user.
		owned := listErr == nil && !holds(before, t.ID, t.Hash)
		if i := slices.IndexFunc(e.removals, func(r removal) bool { return r.ID == t.ID }); i >= 0 {
			// Ours, waiting to be deleted, and now needed again.
			e.removals = slices.Delete(e.removals, i, i+1)
			e.db.PutMeta("removalQueue", e.removals)
			owned = true
		}
		if e.items[hash] != it { // deleted meanwhile
			if owned {
				e.queueRemoval(removal{ID: t.ID})
			}
			return nil
		}
		it.Owned = it.Owned || owned
		it.Phase, it.notice, it.attempts, it.missing = Remote, "", 0, 0
		it.advancedAt = time.Now()
		e.applyTorrent(it, t, set)
		it.Cached = it.Phase == Local
		slog.Info("ajouté sur Debrid-Link", "nom", it.Name, "en cache", it.Cached)
		e.save(it)
		e.nextPoll = time.Now().Add(3 * time.Second)
		return nil
	}

	var wait time.Duration
	var de *debridlink.Error
	switch code := debridlink.Code(err); code {
	case "notAddTorrent":
		if set.CachedOnly {
			return &RejectError{Msg: "absent du cache Debrid-Link (mode « cache uniquement »)"}
		}
		return &RejectError{Msg: err.Error(), keep: time.Hour}
	case "infringingFile", "torrentTooBig", "badTorrentFile", "badArguments":
		return &RejectError{Msg: err.Error(), keep: 24 * time.Hour}
	case "maxTorrent", "maxData":
		wait = 30 * time.Minute
	case "maxTransfer":
		wait = 2 * time.Minute
	case "badToken", "access_denied", "unverifiedEmail":
		wait = 5 * time.Minute
	case "floodDetected":
		wait = time.Hour
		if errors.As(err, &de) && !de.RetryAt.IsZero() {
			wait = time.Until(de.RetryAt)
		}
	default:
		wait = min(15*time.Second<<min(it.attempts, 6), 10*time.Minute)
	}
	it.attempts++
	it.nextTry = time.Now().Add(wait)
	it.notice = err.Error()
	slog.Warn("ajout différé", "nom", it.Name, "raison", err, "nouvel essai dans", wait.Round(time.Second))
	return nil
}

// seedboxBefore returns the content of the seedbox. The answer is reused for a
// minute, so that a burst of additions costs one request.
func (e *Engine) seedboxBefore(ctx context.Context) (map[string]string, error) {
	e.seedboxMu.Lock()
	defer e.seedboxMu.Unlock()
	if e.seedbox != nil && time.Since(e.seedboxAt) < time.Minute {
		return maps.Clone(e.seedbox), nil
	}
	m, err := e.Debrid.Seedbox(ctx)
	if err != nil {
		return nil, err
	}
	e.seedbox, e.seedboxAt = m, time.Now()
	return maps.Clone(m), nil
}

func holds(seedbox map[string]string, id, hash string) bool {
	if _, ok := seedbox[id]; ok {
		return true
	}
	for _, h := range seedbox {
		if strings.EqualFold(h, hash) {
			return true
		}
	}
	return false
}

// noteDebrid remembers the last API error for the interface.
func (e *Engine) noteDebrid(err error) {
	switch code := debridlink.Code(err); {
	case err == nil:
		e.debridErr = ""
	case code == "" || code == "badToken" || code == "access_denied" || code == "floodDetected" ||
		code == "unverifiedEmail" || code == "internalError" || code == "maxTorrent" || code == "maxData":
		e.debridErr = err.Error()
	}
}

// applyTorrent merges full details from the API into an item.
func (e *Engine) applyTorrent(it *Item, t debridlink.Torrent, set Settings) {
	it.RemoteID = t.ID
	it.maint = t.SrvMaint
	if t.TotalSize > 0 {
		it.TotalSize = t.TotalSize
	}
	if fs := t.Files(); len(fs) > 0 && !t.IsZip {
		same := slices.EqualFunc(it.Files, fs, func(f *File, r debridlink.File) bool { return f.ID == r.ID })
		if !same {
			if t.Name != "" {
				it.Name = t.Name
			}
			// A torrent added again has new file IDs: keep what is here.
			old := map[string]*File{}
			for _, f := range it.Files {
				old[f.Path] = f
			}
			it.Files = planFiles(fs, set.IgnoreExt, set.SkipSamples)
			for i, n := range it.Files {
				if f := old[n.Path]; f != nil {
					it.Files[i] = f
					delete(old, n.Path)
				}
			}
			for _, f := range old {
				it.stopFile(f)
			}
			if !slices.ContainsFunc(it.Files, func(f *File) bool { return !f.Skip }) {
				it.setFailed(FailNoFiles, "aucun fichier utile dans ce torrent")
				kick(e.kickArr)
				return
			}
		}
		var sum int64
		for _, f := range fs {
			sum += f.Size
		}
		// A size check can fail the item and stop every other file.
		for i, f := range it.Files {
			f.empty = fs[i].Size == 0 && sum > 0 && sum == t.TotalSize
			e.refreshFile(it, f, fs[i])
		}
	}
	e.applyProgress(it, t.Status, t.Percent, t.Speed, t.Peers)
}

func (e *Engine) applyProgress(it *Item, status int, percent float64, speed int64, peers int) {
	if it.Phase != Remote {
		return
	}
	if percent > it.RemotePercent || speed > 0 || it.advancedAt.IsZero() {
		it.advancedAt = time.Now()
	}
	it.remoteStatus, it.RemotePercent, it.remoteSpeed, it.peers = status, percent, speed, peers
	if percent >= 100 && (status == debridlink.StatusSeeding || status == debridlink.StatusFinished) {
		for _, f := range it.Files {
			f.Percent = 100
		}
	}
	if it.remoteReady() {
		it.Phase, it.RemotePercent, it.remoteSpeed, it.RemoteDoneAt = Local, 100, 0, time.Now()
		slog.Info("prêt sur Debrid-Link", "nom", it.Name)
	}
}

func (e *Engine) submitTick() {
	e.mu.Lock()
	var todo []*Item
	for _, it := range e.items {
		if it.Phase == Pending && !it.Paused && !it.busy && time.Now().After(it.nextTry) {
			it.busy = true
			todo = append(todo, it)
		}
	}
	e.mu.Unlock()
	slices.SortFunc(todo, byPriority)
	for _, it := range todo {
		if e.ctx.Err() != nil {
			return
		}
		if err := e.submit(it); err != nil {
			e.mu.Lock()
			it.setFailed(FailRejected, err.Error())
			e.save(it)
			e.mu.Unlock()
			slog.Warn("torrent refusé", "nom", it.Name, "raison", err)
			kick(e.kickArr)
		}
	}
}

func byPriority(a, b *Item) int {
	return cmp.Or(cmp.Compare(a.Priority, b.Priority), cmp.Compare(a.Hash, b.Hash))
}

// remoteTick polls Debrid-Link. One request covers every torrent, and the pace
// slows down with age: the API bans an endpoint for an hour when called too
// often.
func (e *Engine) remoteTick() {
	e.runRemovals()

	e.mu.Lock()
	now := time.Now()
	var active, details []string
	byID := map[string]*Item{}
	pace := time.Minute
	for _, it := range e.items {
		if it.RemoteID == "" || it.Paused || it.busy || (it.Phase != Remote && it.Phase != Local) {
			continue
		}
		if it.needsURL() {
			details = append(details, it.RemoteID)
			if it.noURLSince.IsZero() {
				it.noURLSince = now
			}
			switch wait := now.Sub(it.noURLSince); {
			case wait < time.Minute:
				pace = min(pace, 5*time.Second)
			case wait < 10*time.Minute:
				pace = min(pace, 30*time.Second)
			default:
				it.notice = "Debrid-Link ne donne pas encore le lien de téléchargement"
			}
		} else if it.noURLSince = (time.Time{}); it.Phase == Remote && len(it.Files) == 0 {
			details = append(details, it.RemoteID)
		} else if it.Phase == Remote {
			active = append(active, it.RemoteID)
		} else {
			continue
		}
		byID[it.RemoteID] = it
		if it.Phase == Remote {
			switch age := now.Sub(it.AddedAt); {
			case age < time.Minute:
				pace = min(pace, 5*time.Second)
			case age < 10*time.Minute:
				pace = min(pace, 10*time.Second)
			case now.Sub(it.advancedAt) < 2*time.Minute:
				pace = min(pace, 20*time.Second)
			}
		}
	}
	if len(byID) == 0 || now.Before(e.nextPoll) {
		e.mu.Unlock()
		return
	}
	e.mu.Unlock()

	set := e.Config.Get()
	ctx, cancel := context.WithTimeout(e.ctx, 40*time.Second)
	defer cancel()
	var err error
	if len(active) > 0 {
		var acts map[string]debridlink.Activity
		acts, err = e.Debrid.Activity(ctx, active)
		if debridlink.Code(err) == "badId" {
			if err = e.dropLost(ctx, byID, &active, &details); err == nil && len(active) > 0 {
				acts, err = e.Debrid.Activity(ctx, active)
			}
		}
		if debridlink.Code(err) == "floodDetected" {
			// That endpoint is blocked: use the other one, slowly.
			details, err, pace = append(details, active...), nil, 2*time.Minute
			active = nil
		}
		if err == nil {
			e.mu.Lock()
			for _, id := range active {
				it := byID[id]
				if it.Phase != Remote {
					continue
				}
				a, ok := acts[id]
				if !ok {
					e.markMissing(it)
					continue
				}
				it.missing = 0
				if len(a.Files) == len(it.Files) {
					for i, f := range it.Files {
						f.Percent = a.Files[i]
					}
				} else {
					details = append(details, id)
				}
				before := it.Phase
				e.applyProgress(it, a.Status, a.Percent, a.Speed, a.Peers)
				if it.needsURL() && !slices.Contains(details, id) {
					details = append(details, id)
				}
				if it.Phase != before {
					e.save(it)
				}
			}
			e.mu.Unlock()
		}
	}
	if err == nil && len(details) > 0 {
		var ts map[string]debridlink.Torrent
		ts, err = e.Debrid.List(ctx, details)
		if debridlink.Code(err) == "badId" {
			if err = e.dropLost(ctx, byID, &active, &details); err == nil && len(details) > 0 {
				ts, err = e.Debrid.List(ctx, details)
			}
		}
		if err == nil {
			e.mu.Lock()
			for _, id := range details {
				it := byID[id]
				if e.items[it.Hash] != it || (it.Phase != Remote && it.Phase != Local) {
					continue
				}
				if t, ok := ts[id]; ok {
					it.missing = 0
					e.applyTorrent(it, t, set)
					if !it.needsURL() {
						it.noURLSince = time.Time{}
					} else if !it.Paused && !it.noURLSince.IsZero() && time.Since(it.noURLSince) >= 10*time.Minute {
						it.setFailed(FailLocal, "Debrid-Link ne fournit pas de lien de téléchargement depuis 10 minutes")
					}
					e.save(it)
				} else {
					e.markMissing(it)
				}
			}
			e.mu.Unlock()
		}
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	e.noteDebrid(err)
	if err != nil && e.ctx.Err() == nil {
		e.pollFails++
		pace = min(10*time.Second<<min(e.pollFails, 5), 5*time.Minute)
		var de *debridlink.Error
		if errors.As(err, &de) && !de.RetryAt.IsZero() {
			pace = time.Until(de.RetryAt)
		}
		slog.Warn("suivi Debrid-Link en échec", "raison", err, "nouvel essai dans", pace.Round(time.Second))
	} else {
		e.pollFails = 0
	}
	e.nextPoll = time.Now().Add(pace)
	e.checkStalled(set)
}

// dropLost looks for the torrents that are no longer in the seedbox. The API
// refuses a whole request because of a single unknown ID, for example when the
// user deleted a torrent on the website.
func (e *Engine) dropLost(ctx context.Context, byID map[string]*Item, lists ...*[]string) error {
	present, err := e.Debrid.Seedbox(ctx)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for id, it := range byID {
		if _, ok := present[id]; !ok {
			delete(byID, id)
			if e.items[it.Hash] == it && it.RemoteID == id {
				e.lost(it)
			}
		}
	}
	for _, l := range lists {
		*l = slices.DeleteFunc(*l, func(id string) bool { return byID[id] == nil })
	}
	return nil
}

// markMissing notes that an answer lacks a torrent.
func (e *Engine) markMissing(it *Item) {
	if it.missing++; it.missing >= 3 {
		e.lost(it)
	}
}

// lost adds a torrent that vanished from the seedbox again.
func (e *Engine) lost(it *Item) {
	it.missing, it.RemoteID, it.Owned = 0, "", false
	if it.resubmits++; it.resubmits > 2 {
		it.setFailed(FailGone, "le torrent a disparu de la seedbox Debrid-Link")
	} else {
		it.Phase, it.nextTry = Pending, time.Time{}
		slog.Warn("disparu de la seedbox, nouvel ajout", "nom", it.Name)
		kick(e.kickSubmit)
	}
	e.save(it)
}

func (e *Engine) checkStalled(set Settings) {
	if set.StallMinutes == 0 {
		return
	}
	for _, it := range e.items {
		if it.Phase != Remote || it.Paused || it.advancedAt.IsZero() {
			continue
		}
		limit := time.Duration(set.StallMinutes) * time.Minute
		if it.maint || it.remoteStatus == debridlink.StatusQueued || it.remoteStatus == debridlink.StatusVerifying {
			limit = max(limit, 24*time.Hour) // not the release's fault
		}
		if idle := time.Since(it.advancedAt); idle > limit {
			it.setFailed(FailStalled, fmt.Sprintf("aucune progression sur Debrid-Link depuis %d min", int(idle.Minutes())))
			e.save(it)
			slog.Warn("torrent abandonné", "nom", it.Name, "raison", it.Error)
			kick(e.kickArr)
		}
	}
}

func (e *Engine) queueRemoval(r removal) {
	if r.ID == "" || slices.ContainsFunc(e.removals, func(o removal) bool { return o.ID == r.ID }) {
		return
	}
	e.removals = append(e.removals, r)
	e.db.PutMeta("removalQueue", e.removals)
	kick(e.kickRemote)
}

// releaseRemote deletes the torrent from the seedbox if Conveyarr added it.
// Private trackers require some seeding first.
func (e *Engine) releaseRemote(it *Item, set Settings) {
	if r := removalFor(it, set); r.ID != "" {
		e.queueRemoval(r)
		it.RemoteID, it.Owned = "", false
	}
}

func removalFor(it *Item, set Settings) removal {
	if !it.Owned || !set.RemoveRemote {
		return removal{}
	}
	r := removal{ID: it.RemoteID}
	if it.Private && set.SeedPrivateHours > 0 && !it.RemoteDoneAt.IsZero() {
		r.After = it.RemoteDoneAt.Add(time.Duration(set.SeedPrivateHours) * time.Hour)
	}
	return r
}

func (e *Engine) runRemovals() {
	e.mu.Lock()
	var ids []string
	if now := time.Now(); now.After(e.nextRemoval) {
		for _, r := range e.removals {
			if now.After(r.After) {
				ids = append(ids, r.ID)
			}
		}
	}
	e.mu.Unlock()
	if len(ids) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(e.ctx, 30*time.Second)
	defer cancel()
	err := e.Debrid.Remove(ctx, ids...)
	if err != nil && debridlink.Code(err) != "badId" {
		slog.Warn("suppression sur Debrid-Link reportée", "raison", err)
		e.mu.Lock()
		e.nextRemoval = time.Now().Add(time.Minute)
		e.mu.Unlock()
		return
	}
	e.seedboxMu.Lock()
	for _, id := range ids {
		delete(e.seedbox, id)
	}
	e.seedboxMu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	e.removals = slices.DeleteFunc(e.removals, func(r removal) bool { return slices.Contains(ids, r.ID) })
	e.db.PutMeta("removalQueue", e.removals)
}
