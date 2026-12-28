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

	nextRemoval time.Time // after a failed deletion

	// Only one change to the seedbox at a time. Readers never wait on HTTP.
	mutating bool
	account  string

	kickSubmit, kickRemote, kickArr chan struct{}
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
	Account string    `json:"account,omitempty"`
	Hash    string    `json:"hash,omitempty"`
	ID      string    `json:"id"`
	After   time.Time `json:"after,omitzero"`
}

func (e *RejectError) Error() string { return e.Msg }

// ErrNotFound means that no item has the given hash.
var ErrNotFound = errors.New("torrent inconnu")

// New loads the saved state.
func New(db *store.Store, cfg *Config, dl *debridlink.Client, aria *aria2.Client, root string) (*Engine, error) {
	e := &Engine{
		Config: cfg, Debrid: dl, Aria: aria, db: db, root: root,
		items: map[string]*Item{}, deleting: map[string]bool{}, categories: map[string]string{}, rejected: map[string]rejection{}, arrDown: map[string]bool{},
		kickSubmit: make(chan struct{}, 1), kickRemote: make(chan struct{}, 1), kickArr: make(chan struct{}, 1),
	}
	if dl != nil {
		set := cfg.Get()
		e.account = dl.Base + "/" + set.DebridScope
		e.Debrid = dl.WithKey(set.DebridKey)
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
	for _, r := range e.removals {
		if r.Account == "" {
			slog.Warn("torrent conservé sur Debrid-Link, origine inconnue dans l’ancienne file", "id", r.ID)
		}
	}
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
		e.restoreFiles(it)
		if it.Account == "" {
			it.Owned = false // older versions inferred ownership from an inventory
		} else if it.Account != e.account && dl != nil {
			it.resetAccount()
		}
		e.items[hash] = it
		return nil
	})
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, it := range e.items {
		if it.RemoteID == "" || dl == nil {
			continue
		}
		if seen[it.RemoteID] {
			it.resetAccount()
		} else if it.Account == "" {
			it.Account = e.account
			slog.Warn("torrent conservé sur Debrid-Link, origine inconnue", "nom", it.Name)
		} else {
			seen[it.RemoteID] = true
			continue
		}
		seen[it.RemoteID] = true
		if err := e.save(it); err != nil {
			return nil, err
		}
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
	purged, known := false, false
	loop(time.Second, nil, func() {
		if !e.Aria.Ready() {
			known = false
			return
		}
		if !purged {
			// Downloads left in an external aria2 by a previous run.
			e.Aria.PurgeUnder(ctx, filepath.Join(e.root, incompleteDir))
			purged = true
		}
		if !known {
			// An external aria2 has its own limits every time it starts.
			known = e.Aria.ApplyTuning(ctx, e.Config.Get().Tuning()) == nil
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
	err := e.db.PutItem(it.Hash, it)
	if err != nil {
		slog.Error("sauvegarde impossible", "nom", it.Name, "err", err)
	}
	return err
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
	if len(r.File) > 0 {
		meta, err = torrent.ParseFile(r.File)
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
	if it := e.items[meta.Hash]; e.deleting[meta.Hash] || (it != nil && it.Removing != nil) {
		e.mu.Unlock()
		return "", errors.New("retrait en cours, réessaie après la suppression")
	}
	if old, ok := e.rejected[meta.Hash]; ok {
		if r.Automatic && time.Now().Before(old.until) {
			e.mu.Unlock()
			return "", old.err
		}
		delete(e.rejected, meta.Hash)
	}
	if err := e.addCategory(r.Category); err != nil {
		e.mu.Unlock()
		return "", err
	}
	if old := e.items[meta.Hash]; old != nil {
		again := old.Phase == Failed
		category, paused, reported := old.Category, old.Paused, old.Reported
		kind, msg, files := old.ErrorKind, old.Error, old.Files
		if r.Category != "" && old.Category != r.Category {
			old.Category = r.Category
		}
		if again {
			retry(old)
			old.Paused = r.Paused
		}
		if again || category != old.Category {
			if err := e.save(old); err != nil {
				if again {
					old.setFailed(kind, msg)
				}
				old.Category, old.Paused, old.Reported, old.Files = category, paused, reported, files
				e.mu.Unlock()
				return "", err
			}
		}
		e.mu.Unlock()
		if again {
			e.wakeRetry()
		}
		return meta.Hash, nil
	}
	now := time.Now()
	it := &Item{
		Hash: meta.Hash, Name: cmp.Or(meta.Name, meta.Hash), Category: r.Category, Tags: r.Tags,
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
	e.mu.Unlock()

	if r.Paused {
		return it.Hash, nil
	}
	if err := e.submit(it, true); err != nil {
		return "", err
	}
	return it.Hash, nil
}

// An interrupted POST may already have succeeded. Check before repeating it.
func (e *Engine) reconcile(dl *debridlink.Client, hash string) (debridlink.Torrent, error) {
	ctx, cancel := context.WithTimeout(e.ctx, 15*time.Second)
	defer cancel()
	present, err := dl.Seedbox(ctx)
	if err != nil {
		return debridlink.Torrent{}, err
	}
	for id, h := range present {
		if h == hash {
			ts, err := dl.List(ctx, []string{id})
			if err == nil && ts[id].ID == "" {
				err = errors.New("ajout Debrid-Link à vérifier")
			}
			return ts[id], err
		}
	}
	return debridlink.Torrent{}, nil
}

// submit returns an error only for a final refusal of a new item.
func (e *Engine) submit(it *Item, initial bool) error {
	e.mu.Lock()
	if e.items[it.Hash] != it || it.Phase != Pending || it.Paused || it.Removing != nil || e.mutating || e.ctx.Err() != nil {
		it.busy = false
		e.mu.Unlock()
		return nil
	}
	set := e.Config.Get()
	dl, account := e.Debrid, e.account
	hash, magnet, name := it.Hash, it.Magnet, it.Name
	check := it.Submitting
	e.mutating = true
	e.mu.Unlock()

	var t debridlink.Torrent
	var err error
	if check {
		t, err = e.reconcile(dl, hash)
	}
	if err == nil && t.ID == "" {
		file := e.db.GetTorrent(hash)
		e.mu.Lock()
		if e.account != account || e.items[hash] != it || it.Paused || it.Phase != Pending || it.Removing != nil {
			if e.account == account {
				it.busy, e.mutating = false, false
			}
			e.mu.Unlock()
			return nil
		}
		it.Submitting, it.Account = true, account
		err = e.save(it)
		e.mu.Unlock()
		if err == nil {
			ctx, cancel := context.WithTimeout(e.ctx, 30*time.Second)
			defer cancel()
			if set.CachedOnly {
				t, err = dl.AddURL(ctx, hash)
			} else if len(file) > 0 {
				t, err = dl.AddFile(ctx, CleanName(name)+".torrent", file)
			} else {
				t, err = dl.AddURL(ctx, magnet)
			}
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.account != account {
		slog.Warn("ajout à vérifier sur l’ancien compte Debrid-Link", "nom", name)
		return nil
	}
	it.busy, e.mutating = false, false
	if err == nil && t.Hash != "" && !strings.EqualFold(t.Hash, hash) {
		err = errors.New("Debrid-Link a renvoyé un autre torrent, ajout à vérifier")
	}
	if err == nil {
		for _, other := range e.items {
			if other != it && other.RemoteID == t.ID {
				err = errors.New("torrent Debrid-Link déjà utilisé par un autre transfert")
				break
			}
		}
	}
	e.noteDebrid(err)
	if err == nil {
		it.Submitting = false
		owned := t.Hash != "" && (t.New || it.Owned && it.RemoteID == t.ID && it.Account == account)
		for _, r := range e.removals {
			if r.Account == account && r.ID == t.ID && r.Hash == hash && t.Hash != "" {
				owned = true
			}
		}
		if !owned {
			slog.Warn("torrent conservé sur Debrid-Link, création par Conveyarr non confirmée", "nom", name)
		}
		if e.items[hash] != it {
			if owned && set.RemoveRemote {
				e.queueRemoval(removal{Account: account, ID: t.ID, Hash: hash})
			}
			return nil
		}
		if it.RemoteID != t.ID {
			it.RemoteDoneAt = time.Time{}
		}
		it.Account, it.Owned = account, owned
		it.Phase, it.notice, it.attempts, it.missing = Remote, "", 0, 0
		it.advancedAt = time.Now()
		it.Idle, it.observedAt = 0, time.Time{}
		e.applyTorrent(it, t, set)
		it.Cached = it.Phase == Local
		slog.Info("ajouté sur Debrid-Link", "nom", it.Name, "en cache", it.Cached)
		if e.save(it) == nil {
			e.removals = slices.DeleteFunc(e.removals, func(r removal) bool { return r.Account == account && r.ID == t.ID })
			e.saveRemovals()
		}
		e.nextPoll = time.Now().Add(3 * time.Second)
		return nil
	}
	if e.items[hash] != it {
		slog.Warn("ajout à vérifier sur Debrid-Link", "nom", name, "err", err)
		return nil
	}
	if !check && debridlink.Code(err) != "" && debridlink.Code(err) != "internalError" {
		it.Submitting = false
	}
	return e.submissionError(it, err, set, initial)
}

func (e *Engine) submissionError(it *Item, err error, set Settings, initial bool) error {
	var wait time.Duration
	var de *debridlink.Error
	switch code := debridlink.Code(err); code {
	case "notAddTorrent":
		if set.CachedOnly {
			return e.refuse(it, &RejectError{Msg: "absent du cache Debrid-Link (mode « cache uniquement »)"}, initial)
		}
		return e.refuse(it, &RejectError{Msg: err.Error(), keep: time.Hour}, initial)
	case "infringingFile", "torrentTooBig", "badTorrentFile", "badArguments":
		return e.refuse(it, &RejectError{Msg: err.Error(), keep: 24 * time.Hour}, initial)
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
	e.save(it)
	slog.Warn("ajout différé", "nom", it.Name, "raison", err, "nouvel essai dans", wait.Round(time.Second))
	return nil
}

func (e *Engine) refuse(it *Item, reject *RejectError, initial bool) error {
	slog.Warn("torrent refusé", "nom", it.Name, "raison", reject)
	if reject.keep > 0 {
		maps.DeleteFunc(e.rejected, func(_ string, r rejection) bool { return time.Now().After(r.until) })
		e.rejected[it.Hash] = rejection{reject, time.Now().Add(reject.keep)}
	}
	if initial {
		if err := e.db.DeleteItem(it.Hash); err != nil {
			it.setFailed(FailRejected, reject.Error())
			return err
		}
		delete(e.items, it.Hash)
		removeEmpty(e.partDir(it))
		return reject
	}
	it.setFailed(FailRejected, reject.Error())
	e.save(it)
	kick(e.kickArr)
	return nil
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
	it.maint = t.SrvMaint || t.ErrorCode != 0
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
				if f := old[n.Path]; f != nil && f.Size == n.Size {
					f.ID, f.Percent, f.url = n.ID, n.Percent, n.url
					it.Files[i] = f
				}
			}
			if !slices.ContainsFunc(it.Files, func(f *File) bool { return !f.Skip }) {
				it.setFailed(FailNoFiles, "aucun fichier utile dans ce torrent")
				kick(e.kickArr)
				return
			}
		} else {
			for i, f := range it.Files {
				f.Percent, f.url = fs[i].Percent, fs[i].URL
				if !f.Done && fs[i].Size > 0 {
					f.Size = fs[i].Size
				}
			}
		}
	}
	e.applyProgress(it, t.Status, t.Percent, t.Speed, t.Peers)
}

func (e *Engine) applyProgress(it *Item, status int, percent float64, speed int64, peers int) {
	if it.Phase != Remote {
		return
	}
	now := time.Now()
	progress := percent > it.RemotePercent || speed > 0
	if progress || !it.observedAt.IsZero() && it.advancedAt.After(it.observedAt) {
		it.Idle = 0
	}
	if progress || it.advancedAt.IsZero() {
		it.advancedAt = now
	}
	// Count only consecutive observations of an actual download.
	if status != debridlink.StatusDownloading || it.maint || percent >= 100 {
		it.observedAt = time.Time{}
	} else {
		if gap := now.Sub(it.observedAt); !progress && !it.advancedAt.After(it.observedAt) && gap <= 3*time.Minute {
			it.Idle += gap
		}
		it.observedAt = now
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
			todo = append(todo, it)
		}
	}
	slices.SortFunc(todo, byPriority)
	e.mu.Unlock()
	for _, it := range todo {
		e.mu.Lock()
		if e.ctx.Err() != nil || e.mutating {
			e.mu.Unlock()
			return
		}
		if it.busy || time.Now().Before(it.nextTry) {
			e.mu.Unlock()
			continue
		}
		it.busy = true
		e.mu.Unlock()
		e.submit(it, false)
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
	dl, account := e.Debrid, e.account
	e.mu.Unlock()

	set := e.Config.Get()
	ctx, cancel := context.WithTimeout(e.ctx, 40*time.Second)
	defer cancel()
	var err error
	if len(active) > 0 {
		var acts map[string]debridlink.Activity
		acts, err = dl.Activity(ctx, active)
		if debridlink.Code(err) == "badId" {
			if err = e.dropLost(ctx, dl, account, byID, &active, &details); err == nil && len(active) > 0 {
				acts, err = dl.Activity(ctx, active)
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
				if account != e.account || it.RemoteID != id || e.items[it.Hash] != it || it.Paused || it.Phase != Remote {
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
		ts, err = dl.List(ctx, details)
		if debridlink.Code(err) == "badId" {
			if err = e.dropLost(ctx, dl, account, byID, &active, &details); err == nil && len(details) > 0 {
				ts, err = dl.List(ctx, details)
			}
		}
		if err == nil {
			e.mu.Lock()
			for _, id := range details {
				it := byID[id]
				if account != e.account || it.RemoteID != id || it.Paused || e.items[it.Hash] != it || (it.Phase != Remote && it.Phase != Local) {
					continue
				}
				if t, ok := ts[id]; ok {
					if t.Hash != "" && !strings.EqualFold(t.Hash, it.Hash) {
						it.Owned = false
						it.notice = "Debrid-Link a renvoyé un autre torrent, suivi suspendu"
						e.save(it)
						continue
					}
					it.missing = 0
					e.applyTorrent(it, t, set)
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
	if e.account != account {
		return
	}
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
	e.checkStalled(set, byID, now)
}

// dropLost looks for the torrents that are no longer in the seedbox. The API
// refuses a whole request because of a single unknown ID, for example when the
// user deleted a torrent on the website.
func (e *Engine) dropLost(ctx context.Context, dl *debridlink.Client, account string, byID map[string]*Item, lists ...*[]string) error {
	present, err := dl.Seedbox(ctx)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.account != account {
		return context.Canceled
	}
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
	if it.Resubmits++; it.Resubmits > 2 {
		it.setFailed(FailGone, "le torrent a disparu de la seedbox Debrid-Link")
	} else {
		it.Phase, it.nextTry = Pending, time.Time{}
		slog.Warn("disparu de la seedbox, nouvel ajout", "nom", it.Name)
		kick(e.kickSubmit)
	}
	e.save(it)
}

func (e *Engine) checkStalled(set Settings, polled map[string]*Item, start time.Time) {
	for id, it := range polled {
		if e.items[it.Hash] != it || it.RemoteID != id || it.Phase != Remote {
			continue
		}
		if it.Paused || it.observedAt.Before(start) || it.missing > 0 {
			it.observedAt = time.Time{}
			continue
		}
		if set.StallMinutes > 0 && it.Idle >= time.Duration(set.StallMinutes)*time.Minute {
			it.setFailed(FailStalled, fmt.Sprintf("aucune progression sur Debrid-Link pendant %d min de suivi", int(it.Idle.Minutes())))
			e.save(it)
			slog.Warn("torrent abandonné", "nom", it.Name, "raison", it.Error)
			kick(e.kickArr)
		}
	}
}

func (e *Engine) queueRemoval(r removal) {
	if r.ID == "" || slices.ContainsFunc(e.removals, func(o removal) bool { return o.ID == r.ID && o.Account == r.Account }) {
		return
	}
	e.removals = append(e.removals, r)
	e.saveRemovals()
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
	if !it.Owned || it.Account == "" || !set.RemoveRemote {
		return removal{}
	}
	r := removal{ID: it.RemoteID, Hash: it.Hash, Account: it.Account}
	if it.Private && set.SeedPrivateHours > 0 && !it.RemoteDoneAt.IsZero() {
		r.After = it.RemoteDoneAt.Add(time.Duration(set.SeedPrivateHours) * time.Hour)
	}
	return r
}

func (e *Engine) runRemovals() {
	e.mu.Lock()
	var ids []string
	sent := map[string]removal{}
	if now := time.Now(); !e.mutating && e.Config.Get().RemoveRemote && now.After(e.nextRemoval) {
		for _, r := range e.removals {
			if r.Account == e.account && r.Account != "" && r.Hash != "" && (e.items[r.Hash] == nil || e.items[r.Hash].Imported) && now.After(r.After) {
				ids = append(ids, r.ID)
				sent[r.ID] = r
			}
		}
	}
	if len(ids) == 0 {
		e.mu.Unlock()
		return
	}
	e.mutating = true
	dl, account := e.Debrid, e.account
	e.mu.Unlock()
	ctx, cancel := context.WithTimeout(e.ctx, 30*time.Second)
	defer cancel()
	confirmed, err := dl.Remove(ctx, ids...)
	if debridlink.Code(err) == "badId" {
		var present map[string]string
		if present, err = dl.Seedbox(ctx); err == nil {
			for _, id := range ids {
				if _, ok := present[id]; !ok {
					confirmed = append(confirmed, id)
				}
			}
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.account != account {
		return
	}
	e.mutating = false
	e.removals = slices.DeleteFunc(e.removals, func(r removal) bool {
		if sent[r.ID] != r || !slices.Contains(confirmed, r.ID) {
			return false
		}
		delete(sent, r.ID)
		return true
	})
	if len(sent) > 0 {
		slog.Warn("retraits sur Debrid-Link non confirmés, nouvel essai dans une minute", "nombre", len(sent), "err", err)
		e.nextRemoval = time.Now().Add(time.Minute)
	}
	e.saveRemovals()
}

func (e *Engine) saveRemovals() {
	if err := e.db.PutMeta("removalQueue", e.removals); err != nil {
		slog.Error("sauvegarde des retraits impossible", "err", err)
	}
}
