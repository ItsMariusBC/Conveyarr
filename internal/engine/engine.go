// Package engine moves torrents from a seedbox service to the local disk, then hands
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
	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
	"github.com/ItsMariusBC/Conveyarr/internal/store"
	"github.com/ItsMariusBC/Conveyarr/internal/torrent"
)

const incompleteDir = ".incomplete"

// Engine owns every item. All fields of items are guarded by mu.
type Engine struct {
	Config *Config
	Aria   *aria2.Client

	services []debrid.Client // without key

	db   *store.Store
	root string
	ctx  context.Context
	wg   sync.WaitGroup

	streams      map[string]*stream
	mounting     map[string]*stream // visible to PROPFIND during the mount check
	streamSecret string

	mu         sync.Mutex
	boxes      []*seedbox // the accounts in use, the main one first
	items      map[string]*Item
	deleting   map[string]bool
	categories map[string]string
	cleanup    *Cleanup
	removals   []removal            // remote torrents left to delete
	arrDown    map[string]time.Time // since when, only used by arrTick

	alerts      alertBook
	meter       meter
	tests       speedTests
	ariaSession string
	publishing  bool

	kickSubmit, kickRemote, kickLocal, kickArr chan struct{}
}

// RejectError lets the caller try another release.
type RejectError struct {
	Msg string
}

type rejection struct {
	Message string
	Until   time.Time
	Place   bool // only a free place is missing
}

// removal is a torrent to delete from the seedbox, not before After.
type removal struct {
	RemoteHash  string    `json:"remoteHash,omitempty"`
	Private     bool      `json:"private,omitempty"`
	SeedMinutes int       `json:"seedMinutes,omitempty"`
	Name        string    `json:"name,omitempty"`
	Size        int64     `json:"size,omitempty"`
	DoneAt      time.Time `json:"doneAt,omitzero"`
	Account     string    `json:"account,omitempty"`
	Hash        string    `json:"hash,omitempty"`
	ID          string    `json:"id"`
	After       time.Time `json:"after,omitzero"`
	Plan        Plan      `json:"plan,omitzero"`
	Foreign     bool      `json:"foreign,omitempty"` // the user's own torrent, with a plan
	Wait        bool      `json:"wait,omitempty"`    // stays at least until it is complete
}

func (e *RejectError) Error() string { return e.Msg }

// ErrInvalidTorrent distinguishes an unreadable file from a release refusal.
var ErrInvalidTorrent = errors.New("fichier .torrent illisible")

// ErrNotFound means that no item has the given hash.
var ErrNotFound = errors.New("torrent inconnu")

// New loads the saved state. The services come without key.
func New(db *store.Store, cfg *Config, services []debrid.Client, aria *aria2.Client, root string) (*Engine, error) {
	e := &Engine{
		Config: cfg, services: services, Aria: aria, db: db, root: root,
		items: map[string]*Item{}, deleting: map[string]bool{}, categories: map[string]string{}, arrDown: map[string]time.Time{},
		kickSubmit: make(chan struct{}, 1), kickRemote: make(chan struct{}, 1), kickLocal: make(chan struct{}, 1), kickArr: make(chan struct{}, 1),
	}
	if err := e.openStreams(); err != nil {
		return nil, err
	}
	if err := e.openAccounts(); err != nil {
		return nil, err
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
	if _, err := db.GetMeta("alerts", &e.alerts); err != nil {
		return nil, err
	}
	if err := e.openStats(); err != nil {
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
			slog.Warn("torrent conservé sur la seedbox, origine inconnue dans l’ancienne file", "id", r.ID)
		}
	}
	set := cfg.Get()
	err := db.EachItem(func(hash string, raw []byte) error {
		it := &Item{unordered: true} // verify the stored order before using /activity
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
		if it.Phase == Local && it.RemoteID != "" && !it.remoteReady() {
			it.Phase, it.Cached = Remote, false
		}
		if b := e.seedbox(it.Account); b != nil && it.Phase == Pending && it.Submitting && time.Now().Before(b.rejected[hash].Until) {
			it.Submitting = false
			it.setFailed(FailSubmission, b.rejected[hash].Message)
		}
		if it.Account == "" {
			it.Owned = false // older versions inferred ownership from an inventory
		} else if e.seedbox(it.Account) == nil && len(e.boxes) > 0 {
			it.resetAccount()
		}
		it.counted = it.Phase == Failed
		e.items[hash] = it
		return nil
	})
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, it := range e.items {
		// Roll back an interrupted rename outside the read transaction above.
		if s := e.streams[it.StreamID]; it.Plex && it.Phase == Local && it.Folder == "" && s != nil && s.Hash == it.Hash {
			if err := e.stopStream(s.ID); err != nil {
				return nil, err
			}
		}
		if it.RemoteID == "" || len(e.boxes) == 0 {
			continue
		}
		account := cmp.Or(it.Account, e.boxes[0].account)
		id := account + "\x00" + it.RemoteID
		if seen[id] {
			it.resetAccount()
		} else if it.Account == "" {
			it.Account = account
			slog.Warn("torrent conservé sur la seedbox, origine inconnue", "nom", it.Name)
		} else {
			seen[id] = true
			continue
		}
		seen[id] = true
		if err := e.save(it); err != nil {
			return nil, err
		}
	}
	e.restoreHashes()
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
		e.publishStreams()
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
	loop(2*time.Second, e.kickRemote, e.pollAccounts)
	loop(15*time.Second, e.kickArr, e.arrTick)
	loop(5*time.Second, nil, e.finishKeeps)
	e.resumeReplacements()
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
	e.saveStats()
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
	e.countFailed(it)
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

// AddRequest describes a transfer. Set Magnet, File or Link.
type AddRequest struct {
	Plex        bool
	Link        string
	Password    string
	Streaming   *bool  // nil follows the application
	NZB         string // original filename when File is an NZB
	SeedMinutes int
	Magnet      string
	File        []byte
	Category    string
	Tags        []string
	Paused      bool
	Plan        Plan
	Provider    string // the only service to use, if any
	Choose      bool   // wait for ChooseFiles
	// Automatic requests come from Radarr and Sonarr, which may offer the same
	// refused release at every search.
	Automatic bool
}

// Add registers a torrent and submits it to the seedbox right away, so that a
// refusal reaches Radarr/Sonarr while they can still pick another release. A
// temporary problem is not an error: the torrent waits.
func (e *Engine) Add(r AddRequest) (string, error) {
	var meta torrent.Meta
	var err error
	source := ""
	if r.Link != "" {
		source = Web
		r.Plan, r.SeedMinutes, r.Magnet, r.File, r.Choose = Plan{}, 0, "", nil, false
		meta, err = e.webMeta(r)
	} else if r.NZB != "" {
		if !e.Config.Get().UsenetEnabled() {
			return "", errors.New("active Usenet avec TorBox dans les réglages")
		}
		source = Usenet
		r.Provider, r.Plan, r.SeedMinutes, r.Magnet = "torbox", Plan{}, 0, ""
		meta, err = nzbMeta(r.File, r.NZB)
	} else if r.File != nil {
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
	if err := r.Plan.Check(); err != nil {
		return "", err
	}
	if e.Config.Get().DebridKey == "" {
		return "", errors.New("clé API du débrideur non configurée")
	}

	e.mu.Lock()
	if source != Web && (r.Provider != "" || r.Plan.needsSharing()) && !e.hasTarget(&Item{Source: source, Want: r.Provider, Plan: r.Plan}, nil) {
		e.mu.Unlock()
		if r.Plan.needsSharing() {
			return "", debrid.ErrUnsupported
		}
		return "", errors.New("ce débrideur n’est pas utilisé")
	}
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
	if old != nil && old.Source != source {
		e.mu.Unlock()
		return "", &RejectError{Msg: "cette empreinte appartient déjà à un autre transfert"}
	}
	if source == "" {
		// A magnet alone cannot tell whether the tracker is private.
		var saved sharing
		if _, err := e.db.GetMeta("sharing:"+meta.Hash, &saved); err != nil {
			e.mu.Unlock()
			return "", err
		}
		meta.Private = meta.Private || saved.Private
		r.SeedMinutes = max(r.SeedMinutes, saved.Minutes)
	}
	for _, b := range e.boxesFor(source) {
		if refused := b.rejected[meta.Hash]; r.Automatic && (old == nil || old.Phase == Failed) && time.Now().Before(refused.Until) {
			e.mu.Unlock()
			return "", &RejectError{Msg: refused.Message}
		}
	}
	if old != nil {
		private, minutes := old.Private || meta.Private, max(old.SeedMinutes, r.SeedMinutes)
		if private != old.Private || minutes != old.SeedMinutes {
			old.Private, old.SeedMinutes = private, minutes
			err = e.save(old)
		}
		if err == nil {
			err = e.duplicate(old, r)
		}
		e.mu.Unlock()
		if err != nil {
			return "", err
		}
		return meta.Hash, nil
	}
	now := time.Now()
	it := &Item{
		Source: source, Hash: meta.Hash, HashV2: meta.HashV2, Name: cmp.Or(meta.Name, meta.Hash), Category: r.Category, Manual: !r.Automatic, Tags: slices.Clone(r.Tags),
		Link: r.Link, Password: r.Password, Magnet: r.Magnet, Private: meta.Private, SeedMinutes: r.SeedMinutes, Phase: Pending, Paused: r.Paused,
		Priority: now.UnixMilli(), AddedAt: now, TotalSize: meta.Size, busy: !r.Paused,
		Plan: r.Plan, Want: r.Provider, Choosing: r.Choose, Plex: r.Plex,
	}
	if err := it.setStreaming(e.Config.Get(), r.Streaming); err != nil {
		e.mu.Unlock()
		return "", err
	}
	if err := e.register(it, r.File); err != nil {
		e.mu.Unlock()
		return "", err
	}
	if r.Paused {
		e.mu.Unlock()
		return it.Hash, nil
	}
	it.adding = make(chan struct{})
	e.mu.Unlock()

	err = e.submit(it, true) // a final refusal removes the item
	e.mu.Lock()
	defer e.mu.Unlock()
	if err == nil && e.items[it.Hash] != it {
		err = ErrNotFound
	}
	it.addErr = err
	close(it.adding)
	it.adding = nil
	if err != nil {
		return "", err
	}
	return it.Hash, nil
}

func (e *Engine) register(it *Item, file []byte) error {
	if err := e.addCategory(it.Category); err != nil {
		return err
	}
	if err := e.reservePart(it); err != nil {
		return err
	}
	if err := e.db.CreateItem(it.Hash, it, file); err != nil {
		removeEmpty(e.partDir(it))
		return err
	}
	e.items[it.Hash] = it
	return nil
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
			return &RejectError{Msg: fmt.Sprintf("ce transfert est déjà suivi dans la catégorie « %s »", it.Category)}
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
		e.pollSoon()
	}
	kick(e.kickArr)
	kick(e.kickSubmit)
	kick(e.kickRemote)
	return nil
}

// inventory reads the account just before an addition. It also returns the ID
// of the torrent if the account already has it.
func (e *Engine) inventory(dl debrid.Client, hash string) (present map[string]string, id string, err error) {
	ctx, cancel := context.WithTimeout(e.ctx, 15*time.Second)
	defer cancel()
	present, err = dl.Seedbox(ctx)
	for i, h := range present {
		if h == hash {
			id = i
		}
	}
	return present, id, err
}

// details finds the torrent left by an interrupted addition.
func (e *Engine) details(dl debrid.Client, id string) (debrid.Torrent, error) {
	ctx, cancel := context.WithTimeout(e.ctx, 15*time.Second)
	defer cancel()
	ts, err := dl.List(ctx, []string{id})
	if err == nil && ts[id].ID == "" {
		err = errors.New("réponse sans ce transfert")
	}
	return ts[id], err
}

// submit returns an error only for a final refusal of a new item. A torrent goes
// to one account, and to the next one if that one cannot take it.
func (e *Engine) submit(it *Item, initial bool) error {
	if it.Source == Web && !initial {
		e.WebHosts(e.ctx)
	}
	set := e.Config.Get()
	end := time.Now().Add(30 * time.Second)
	var cached []string
	e.mu.Lock()
	defer e.mu.Unlock()
	if it.Source == "" && len(e.boxes) > 1 && !it.Submitting && it.RemoteID == "" && len(e.choose(it, set, nil)) > 1 {
		e.mu.Unlock()
		cached = e.cacheHint(e.ctx, it.Hash)
		e.mu.Lock()
	}
	for {
		it.sending = nil
		if e.items[it.Hash] != it || it.Phase != Pending || it.Paused || it.Removing != nil || e.ctx.Err() != nil {
			it.busy = false
			return nil
		}
		if it.FromAccount {
			it.busy = false
			if it.RemoteID == "" {
				it.setFailed(FailGone, "ce torrent n’est plus disponible sur le compte")
			} else {
				it.Phase = Remote
				b := e.seedbox(it.Account)
				if b != nil {
					b.list.soon()
				}
			}
			return e.save(it)
		}
		next := e.choose(it, set, cached)
		if len(next) == 0 {
			free := e.nextFree(it, nil)
			if it.Source == Web && free.Message == "" {
				free.Message = "Aucun débrideur disponible pour cet hébergeur."
				for _, b := range e.boxesFor(Web) {
					if hostStatus(b.hosts.domains, webDomain(it.Link)) == debrid.Quota {
						free.Message = "Le quota de l’hébergeur est atteint."
					}
				}
				free.Until = time.Now().Add(15 * time.Minute)
			}
			if it.Source == Usenet && free.Message == "" {
				free.Message = "Active TorBox pour reprendre ce transfert Usenet."
			}
			it.busy, it.notice, it.nextTry = false, free.Message, free.Until
			if it.notice == "" {
				it.notice = "Aucun débrideur disponible pour ce transfert"
			}
			return nil
		}
		b := next[0]
		if b.mutating {
			// The application waits for the answer to a new torrent.
			if !initial || time.Now().After(end) {
				it.busy = false
				return nil
			}
			it.sending = b
			e.mu.Unlock()
			time.Sleep(50 * time.Millisecond)
			e.mu.Lock()
			if it.sending != b {
				return nil // the accounts have changed, this torrent starts again
			}
			continue
		}
		if again, err := e.submitTo(b, it, set, initial, len(next) > 1); !again {
			return err
		}
	}
}

// submitTo is called with mu held, and releases it during the requests. It
// returns true to try another account, only if there is one.
func (e *Engine) submitTo(b *seedbox, it *Item, set Settings, initial, more bool) (again bool, _ error) {
	dl, account := b.dl, b.account
	hash, magnet, name := it.Hash, it.Magnet, it.Name
	link, password := it.Link, it.Password
	remoteHash := hash
	if it.Source == Usenet {
		remoteHash = cmp.Or(it.RemoteHash, hash)
	}
	seed := b.canShare() && (it.Private && set.SeedPrivateHours > 0 || it.SeedMinutes > 0 || set.SeedHours > 0 || it.Plan.Mode != "")
	never := it.Plan.Mode == PlanHours && it.Plan.Hours == 0
	wait := it.Choosing
	cachedOnly := it.Source != Web && set.cachedOnly(it.Category)
	check := it.Submitting
	it.sending, b.mutating = b, true
	e.mu.Unlock()

	var t debrid.Torrent
	var err error
	// The service answers the same way whether it creates the torrent or already
	// has it: only what was absent just before was created by Conveyarr.
	present, known, listErr := e.inventory(dl, remoteHash)
	if check || (dl.ID() == "realdebrid" || b.source == Web) && known != "" { // Real-Debrid would create a second copy
		if err = listErr; err == nil && known != "" {
			t, err = e.details(dl, known)
		}
		if err != nil {
			err = fmt.Errorf("ajout à vérifier sur %s, %v", dl.Name(), err)
		} else if dl.ID() == "realdebrid" && t.ID != "" && cachedOnly && !remoteComplete(t.Status, t.Percent) {
			err = &debrid.Error{Service: dl.Name(), Code: "notAddTorrent", Message: "le torrent n'est pas dans le cache"}
		}
	}
	skip := !check && more && listErr != nil // nothing was sent to a service that does not answer
	if skip {
		err = listErr
	}
	if err == nil && t.ID == "" {
		file := e.db.GetTorrent(hash)
		e.mu.Lock()
		if it.sending != b || e.items[hash] != it || it.Paused || it.Phase != Pending || it.Removing != nil {
			b.mutating = false
			if it.sending == b {
				it.sending, it.busy = nil, false
			}
			return false, nil
		}
		if old, ok := b.rejected[hash]; ok {
			delete(b.rejected, hash)
			if err = e.saveRejected(b); err != nil {
				b.rejected[hash] = old
			}
		}
		if err == nil {
			if it.Account != account {
				e.leave(it, set)
			}
			it.Submitting, it.Account = true, account
			err = e.save(it)
		}
		e.mu.Unlock()
		if err == nil {
			ctx, cancel := context.WithTimeout(e.ctx, 30*time.Second)
			defer cancel()
			t, err = dl.Add(ctx, debrid.Request{Hash: remoteHash, Link: link, Password: password, Name: CleanName(name), Magnet: magnet, File: file, CachedOnly: cachedOnly, Present: present, Seed: seed, NoSeed: never, Wait: wait, NoQueue: more})
		}
	}
	e.mu.Lock()
	b.mutating = false
	b.stale()
	_, existed := present[t.ID]
	if debrid.Code(err) == "notAddTorrent" && t.ID != "" && !existed {
		// A cache miss needs cleanup even when normal removals are disabled.
		e.queueRemoval(removal{ID: t.ID, Hash: hash, Account: account, Plan: Plan{Mode: PlanHours}})
	}
	if it.sending != b {
		slog.Warn("ajout à vérifier sur l’ancien compte "+dl.Name(), "nom", name)
		return false, nil
	}
	it.sending = nil
	if err == nil && it.Source == "" && t.Hash != "" && !strings.EqualFold(t.Hash, hash) {
		err = errors.New(dl.Name() + " a renvoyé un autre torrent, ajout à vérifier")
	}
	if err == nil {
		for _, other := range e.items {
			if other != it && other.RemoteID == t.ID && other.Account == account {
				err = errors.New("ce téléchargement sur " + dl.Name() + " est déjà suivi")
				break
			}
		}
	}
	b.note(err)
	if err != nil && more && !it.Private && (skip || anotherMayAccept(err)) {
		switch debrid.Code(err) {
		case "maxTorrent", "maxData", "maxTransfer":
			e.limited(b, err)
		}
		it.Tried = append(it.Tried, dl.ID())
		it.Submitting = false
		e.save(it)
		slog.Info("torrent proposé à un autre service", "nom", name, "raison", err)
		return true, nil
	}
	it.busy = false
	if err == nil {
		it.Submitting = false
		owned := listErr == nil && known == "" && !existed && !t.Existing || it.Owned && it.RemoteID == t.ID && it.Account == account
		if it.Source != "" {
			it.RemoteHash = t.Hash
			for _, h := range present {
				if t.Hash != "" && strings.EqualFold(t.Hash, h) && it.RemoteID != t.ID {
					owned = false
					break
				}
			}
		}
		if it.RemoteID != t.ID {
			if it.Owned {
				slog.Warn("ancien transfert conservé sur "+dl.Name()+", identifiant modifié", "nom", name)
			}
			it.RemoteDoneAt = time.Time{}
		}
		for _, r := range e.removals {
			if r.Account != account || r.Hash != hash {
				continue
			}
			it.Private = it.Private || r.Private
			it.SeedMinutes = max(it.SeedMinutes, r.SeedMinutes)
			it.KeepUntil = later(it.KeepUntil, r.After)
			if it.Plan.Mode == "" {
				it.Plan = r.Plan
			}
			if r.ID == t.ID {
				owned = owned || !r.Foreign
				it.RemoteDoneAt = later(it.RemoteDoneAt, r.DoneAt)
			}
		}
		if listErr != nil {
			slog.Warn("liste du compte illisible, ce transfert restera sur "+dl.Name(), "nom", name, "err", listErr)
		} else if !owned {
			slog.Info("transfert déjà présent sur "+dl.Name()+", il y restera", "nom", name)
		}
		it.Account, it.Owned, it.Reselected = account, owned, t.Reselected
		if !owned && !b.canShare() && it.Plan.ends() {
			it.Plan = Plan{} // a plan from another service cannot authorize removal here
		}
		if e.items[hash] != it {
			it.RemoteID = t.ID
			if remoteComplete(t.Status, t.Percent) && it.RemoteDoneAt.IsZero() {
				it.RemoteDoneAt = time.Now()
			}
			e.queueRemoval(removalFor(it, e.Config.Get()))
			return false, nil
		}
		it.Phase, it.notice, it.attempts, it.missing = Remote, "", 0, 0
		it.advancedAt = time.Now()
		it.Idle, it.observedAt = 0, time.Time{}
		it.confirming = nil
		e.applyTorrent(it, t, set)
		it.confirming = nil      // /add can return preliminary metadata
		if it.Phase == Pending { // Keep the removal queued by tryAnother.
			e.save(it)
			return false, nil
		}
		it.Cached = it.Phase == Local
		slog.Info("ajouté sur "+dl.Name(), "nom", it.Name, "en cache", it.Cached)
		if it.Resubmits == 0 {
			e.tellStep(AlertAdded, it)
		}
		if e.save(it) == nil {
			e.removals = slices.DeleteFunc(e.removals, func(r removal) bool { return r.Account == account && r.ID == t.ID })
			e.saveRemovals()
		}
		if it.needsURL() || it.Phase == Remote && it.needsDetails() {
			b.list.soon()
		} else if it.Phase == Remote {
			b.activity.soon()
		}
		return false, nil
	}
	if e.items[hash] != it {
		slog.Warn("ajout à vérifier sur "+dl.Name(), "nom", name, "err", err)
		return false, nil
	}
	return false, e.submissionError(b, it, err, set, initial)
}

// leave detaches a transfer from its account. The torrent stays there until the
// end of its sharing.
func (e *Engine) leave(it *Item, set Settings) {
	e.queueRemoval(removalFor(it, set))
	it.RemoteID, it.Owned, it.RemoteDoneAt = "", false, time.Time{}
}

func (e *Engine) submissionError(b *seedbox, it *Item, err error, set Settings, initial bool) error {
	var wait time.Duration
	var de *debrid.Error
	code := debrid.Code(err)
	if errors.As(err, &de) && de.Status >= 500 && !(de.Status == 509 && code == "maxTransfer") {
		code = "internalError"
	}
	if code != "" && code != "internalError" {
		it.Submitting = false
	}
	var free rejection
	cachedOnly := it.Source != Web && set.cachedOnly(it.Category)
	if !cachedOnly && it.Want == "" && !it.Private {
		free = e.nextFree(it, b)
	}
	if !free.Until.IsZero() && (code == "notAddTorrent" || code == "torrentTooBig") {
		it.Tried = append(it.Tried, b.dl.ID())
		it.notice, it.nextTry = free.Message, free.Until // the other account may accept it then
		e.save(it)
		return nil
	}
	switch code {
	case "alreadyAdded":
		return e.refuse(b, it, err.Error(), FailSubmission, time.Hour, initial)
	case "notAddTorrent":
		msg := err.Error()
		if cachedOnly {
			msg += " en mode « cache uniquement »"
		}
		return e.refuse(b, it, msg+". Réessaie plus tard.", FailSubmission, time.Hour, initial)
	case "hostQuota", "hostDown":
		wait = 15 * time.Minute
	case "fileNotFound", "folder", "badFilePassword", "hostNotValid", "infringingFile", "torrentTooBig", "badTorrentFile":
		return e.refuse(b, it, err.Error(), FailRejected, 24*time.Hour, initial)
	case "maxTorrent", "maxData", "maxTransfer":
		wait = e.limited(b, err)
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
	if !free.Until.IsZero() && free.Until.Before(it.nextTry) {
		it.nextTry = free.Until
	}
	it.notice = err.Error()
	e.save(it)
	slog.Warn("ajout différé", "nom", it.Name, "raison", err, "nouvel essai dans", wait.Round(time.Second))
	return nil
}

func (e *Engine) refuse(b *seedbox, it *Item, msg, kind string, keep time.Duration, initial bool) error {
	if len(it.Hash) == 64 {
		msg = "Torrent v2 refusé. " + msg
	}
	slog.Warn("transfert refusé", "nom", it.Name, "raison", msg)
	maps.DeleteFunc(b.rejected, func(_ string, r rejection) bool { return time.Now().After(r.Until) })
	b.rejected[it.Hash] = rejection{Message: msg, Until: time.Now().Add(keep)}
	if err := e.saveRejected(b); err != nil {
		it.setFailed(kind, msg)
		e.save(it)
		return err
	}
	if initial {
		if err := e.db.DeleteItem(it.Hash); err != nil {
			it.setFailed(kind, msg)
			return err
		}
		delete(e.items, it.Hash)
		removeEmpty(e.partDir(it))
		return &RejectError{Msg: msg}
	}
	it.setFailed(kind, msg)
	e.save(it)
	kick(e.kickArr)
	return nil
}

// applyTorrent merges full details from the API into an item.
func (e *Engine) applyTorrent(it *Item, t debrid.Torrent, set Settings) {
	it.RemoteID = t.ID
	if it.Source == Web && !it.webFile(t) {
		return
	}
	if it.Source == Usenet {
		if it.RemoteHash == "" {
			it.RemoteHash = t.Hash
		}
		if t.Failed {
			e.remoteRejected(it, "TorBox n’a pas pu télécharger, réparer ou extraire ce NZB.")
			return
		}
	} else if it.Source == "" {
		it.Private = it.Private || t.Private
	}
	if b := e.seedbox(it.Account); b != nil && b.dl.ID() == "realdebrid" {
		if t.Waiting && !it.Owned {
			it.Choosing = true // leave an existing selection to its owner
		}
		if t.IsZip {
			t.Failed = true // the single retry was unsuccessful or unavailable
		}
	}
	if t.Failed && t.ErrorString != "" {
		e.remoteRejected(it, e.service(it)+" : "+t.ErrorString)
		return
	}
	switch {
	case t.ErrorString != "":
		it.notice = e.service(it) + " : " + t.ErrorString
	case t.ErrorCode != 0:
		it.notice = fmt.Sprintf("Erreur %d sur %s", t.ErrorCode, e.service(it))
	case t.SrvMaint:
		it.notice = "Maintenance sur " + e.service(it)
	case it.maint:
		it.notice = ""
	}
	it.maint = t.SrvMaint || t.ErrorCode != 0 || t.ErrorString != ""
	it.Waiting = t.Waiting
	if t.TotalSize > 0 {
		it.TotalSize = t.TotalSize
	}
	fs, ordered := t.Files()
	it.unordered = !ordered
	var sum int64
	for _, f := range fs {
		sum += f.Size
	}
	same := slices.EqualFunc(it.Files, fs, func(f *File, r debrid.File) bool { return f.ID == r.ID })
	replan := !same || it.Incomplete
	complete := len(fs) > 0 && !t.IsZip && (sum == it.TotalSize || it.TotalSize == 0 && !replan)
	// When totals disagree, compare consecutive detailed lists without their
	// changing URLs, percentages or traversal order.
	previous := it.confirming
	it.confirming = nil
	if !complete && !t.IsZip && t.Nodes != nil && !it.maint && remoteComplete(t.Status, t.Percent) {
		it.confirming = make(map[string]int64, len(fs))
		for _, f := range fs {
			it.confirming[f.Path] = f.Size
		}
		complete = previous != nil && maps.Equal(it.confirming, previous)
	}
	it.Incomplete = !complete || len(fs) == 0
	if complete && len(fs) == 0 {
		msg := e.service(it) + " ne fournit aucun fichier pour ce transfert. Réessaie plus tard."
		if !e.tryAnother(it, msg) {
			it.setFailed(FailLocal, msg)
		}
		return
	}
	if len(fs) > 0 && !t.IsZip {
		set.IgnoreExt = set.ignoredExtensions(it.Category)
		if replan {
			if it.Source == "" && t.Name != "" {
				it.Name = t.Name
			}
			it.replan(fs, set)
		}
		if !it.Incomplete && !it.Choosing && !slices.ContainsFunc(it.Files, func(f *File) bool { return !f.Skip }) {
			it.excluded(set)
			if it.ErrorKind == FailNoFiles {
				kick(e.kickArr)
			}
			return
		}
		// A size check can fail the item and stop every other file.
		for i, r := range fs {
			f := it.Files[i]
			f.empty = r.Size == 0 && sum > 0 && !it.Incomplete
			e.refreshFile(it, f, r)
		}
	}
	if it.Phase == Local && !it.remoteReady() {
		it.Phase, it.Cached = Remote, false
	}
	e.applyProgress(it, t.Status, t.Percent, t.Speed, t.Peers)
}

func (it *Item) replan(fs []debrid.File, set Settings) {
	// A torrent added again has new file IDs: keep what is here.
	old := map[string]*File{}
	for _, f := range it.Files {
		old[f.Path] = f
	}
	it.Files = planFiles(fs, set)
	if it.Wanted != nil {
		for _, f := range it.Files {
			f.Skip = !slices.Contains(it.Wanted, f.Path)
		}
	}
	for i, n := range it.Files {
		if f := old[n.Path]; f != nil {
			f.Skip = n.Skip && !f.Done
			if f.Skip {
				it.stopFile(f)
			}
			if f.ID != n.ID {
				f.retries, f.next = 0, time.Time{}
			}
			it.Files[i] = f
			delete(old, n.Path)
		}
	}
	for _, f := range old {
		it.stopFile(f)
		if it.Incomplete && (f.Done || f.SourceID != "" || f.Completed > 0) {
			f.Percent, f.url = 0, ""
			it.Files = append(it.Files, f)
		}
	}
}

func remoteComplete(status int, percent float64) bool {
	return percent >= 100 && (status == debrid.StatusSeeding || status == debrid.StatusFinished)
}

func (e *Engine) applyProgress(it *Item, status int, percent float64, speed int64, peers int) {
	if remoteComplete(status, percent) && it.RemoteDoneAt.IsZero() {
		it.RemoteDoneAt = time.Now()
		if b := e.seedbox(it.Account); b != nil {
			b.stale()
		}
	}
	if it.Phase != Remote {
		return
	}
	pause := "Transfert en pause sur " + e.service(it)
	if !it.maint && status == debrid.StatusPaused && !it.Choosing {
		it.notice = pause
	} else if it.notice == pause {
		it.notice = ""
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
	if status != debrid.StatusDownloading || it.maint || percent >= 100 {
		it.observedAt = time.Time{}
	} else {
		if gap := now.Sub(it.observedAt); !progress && !it.advancedAt.After(it.observedAt) && gap <= 3*time.Minute {
			it.Idle += gap
		}
		it.observedAt = now
	}
	it.remoteStatus, it.RemotePercent, it.remoteSpeed, it.peers = status, percent, speed, peers
	if it.remoteReady() {
		it.Phase, it.remoteSpeed = Local, 0
		slog.Info("prêt sur "+e.service(it), "nom", it.Name)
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
	// Probe a lifted quota with one waiting transfer per tick.
	probe := false
	for _, b := range e.boxes {
		if b.full() || b.quota.Until.IsZero() {
			continue
		}
		if len(todo) > 1 {
			probe = true
		} else if len(todo) == 1 {
			b.quota = rejection{}
		}
	}
	if probe {
		todo = todo[:1]
	}
	e.mu.Unlock()
	for _, it := range todo {
		e.mu.Lock()
		if e.ctx.Err() != nil {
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

type poll struct {
	next  time.Time
	fails int
}

func (p *poll) soon() {
	at := time.Now().Add(3 * time.Second)
	if p.fails == 0 && (p.next.IsZero() || p.next.After(at)) {
		p.next = at
	}
}

func (p *poll) schedule(err error, pace time.Duration) {
	if err != nil {
		p.fails++
		pace = min(10*time.Second<<min(p.fails, 5), 5*time.Minute)
		var de *debrid.Error
		if errors.As(err, &de) && !de.RetryAt.IsZero() {
			pace = time.Until(de.RetryAt)
		}
		slog.Warn("suivi de la seedbox en échec", "raison", err, "nouvel essai dans", pace.Round(time.Second))
	} else {
		p.fails = 0
	}
	p.next = time.Now().Add(pace)
}

func (it *Item) needsDetails() bool {
	return len(it.Files) == 0 || it.Incomplete || it.unordered || it.maint || remoteComplete(it.remoteStatus, it.RemotePercent)
}

// pollAccounts never lets a slow service hold back another one.
func (e *Engine) pollAccounts() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, b := range e.boxes {
		if b.polling {
			continue
		}
		b.polling = true
		e.wg.Go(func() {
			e.remoteTick(b)
			e.mu.Lock()
			b.polling = false
			e.mu.Unlock()
		})
	}
}

// Both endpoints batch their requests and have independent rate limits.
func (e *Engine) remoteTick(b *seedbox) {
	e.fetchNew(b)
	e.runRemovals(b)
	if b.source == "" {
		e.checkStreams(b)
		e.makeRoom(b)
		e.watch(b)
	}

	set := e.Config.Get()
	e.mu.Lock()
	now := time.Now()
	activityDue, listDue := !now.Before(b.activity.next), !now.Before(b.list.next)
	var active, details []string
	byID, missing := map[string]*Item{}, map[string]*Item{}
	pace := time.Minute
	for _, it := range e.items {
		id := it.RemoteID
		if id == "" || it.Account != b.account || it.Paused || it.busy || it.Removing != nil {
			continue
		}
		retention := (it.Phase == Local || it.Phase == Done) && it.RemoteDoneAt.IsZero() && b.canShare() && (it.Owned && (it.Private || it.SeedMinutes > 0 || set.SeedHours > 0) || it.Plan.ends())
		if it.Phase != Remote && it.Phase != Local && !retention {
			continue
		}
		if it.missing >= 3 {
			if listDue {
				missing[id] = it
			}
			continue
		}
		stuck := it.stuck()
		if stuck || it.Phase == Remote && it.needsDetails() {
			if !listDue {
				continue
			}
			details = append(details, id)
		} else if activityDue && (it.Phase == Remote || retention) {
			active = append(active, id)
		} else {
			continue
		}
		byID[id] = it
		if stuck {
			switch wait := now.Sub(it.noURLSince); {
			case it.noURLSince.IsZero() || wait < time.Minute:
				pace = min(pace, 5*time.Second)
			case wait < 10*time.Minute:
				pace = min(pace, 30*time.Second)
			default:
				it.notice = e.service(it) + " ne donne pas encore le lien de téléchargement"
			}
		}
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
	dl := b.dl
	// The item may have left for another account during a request.
	left := func(it *Item, id string) bool {
		return !slices.Contains(e.boxes, b) || it.Account != b.account || it.RemoteID != id || e.items[it.Hash] != it || it.Paused || it.busy || it.Removing != nil
	}
	e.mu.Unlock()
	if len(byID) == 0 && len(missing) == 0 {
		return
	}

	var activityErr, listErr error
	if len(active) > 0 {
		ctx, cancel := context.WithTimeout(e.ctx, 40*time.Second)
		acts, err := dl.Activity(ctx, active)
		cancel()
		activityErr = err
		e.mu.Lock()
		for _, id := range active {
			it := byID[id]
			if left(it, id) {
				continue
			}
			a, ok := acts[id]
			if !ok {
				if debrid.Code(err) == "floodDetected" && it.Phase == Remote {
					details = append(details, id)
				} else if it.markMissing(err) {
					missing[id] = it
				}
				continue
			}
			it.missing = 0
			if it.Phase != Remote {
				if remoteComplete(a.Status, a.Percent) && it.RemoteDoneAt.IsZero() {
					it.RemoteDoneAt = time.Now()
					b.stale()
					e.save(it)
				}
				continue
			}
			if len(a.Files) == len(it.Files) {
				for i, f := range it.Files {
					f.Percent = a.Files[i]
				}
			} else {
				it.Incomplete = true
			}
			before, done := it.Phase, it.RemoteDoneAt
			e.applyProgress(it, a.Status, a.Percent, a.Speed, a.Peers)
			if it.needsURL() || it.Phase == Remote && it.needsDetails() {
				details = append(details, id)
			}
			if it.Phase != before || it.RemoteDoneAt != done || it.Incomplete {
				e.save(it)
			}
		}
		e.mu.Unlock()
	}
	if listDue && len(details) > 0 {
		ctx, cancel := context.WithTimeout(e.ctx, 40*time.Second)
		ts, err := dl.List(ctx, details)
		cancel()
		listErr = err
		set := e.Config.Get()
		e.mu.Lock()
		for _, id := range details {
			it := byID[id]
			if left(it, id) || it.Phase != Remote && it.Phase != Local {
				continue
			}
			t, ok := ts[id]
			if !ok {
				if it.markMissing(err) {
					missing[id] = it
				}
				continue
			}
			expected := it.Hash
			if it.Source != "" {
				expected = it.RemoteHash
			}
			if t.Hash != "" && expected != "" && !strings.EqualFold(t.Hash, expected) {
				it.Owned = false
				it.notice = dl.Name() + " a renvoyé un autre transfert, suivi suspendu"
				e.save(it)
				continue
			}
			it.missing = 0
			if dl.ID() == "realdebrid" && it.Owned && !it.Choosing && (t.Waiting || t.IsZip && !it.Reselected) {
				listErr = cmp.Or(listErr, e.selectRemote(dl, it, t, left))
				continue
			}
			e.applyTorrent(it, t, set)
			if !it.stuck() {
				it.noURLSince = time.Time{}
			} else if it.noURLSince.IsZero() {
				it.noURLSince = time.Now()
			} else if time.Since(it.noURLSince) >= 10*time.Minute {
				msg := dl.Name() + " ne fournit pas de lien de téléchargement depuis 10 minutes"
				if !e.tryAnother(it, msg) {
					it.setFailed(FailLocal, msg)
				}
			}
			e.save(it)
		}
		e.mu.Unlock()
	}
	if listDue && len(missing) > 0 && (listErr == nil || debrid.Code(listErr) == "badId") {
		listErr = e.dropLost(b, dl, missing, left)
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if !slices.Contains(e.boxes, b) || e.ctx.Err() != nil {
		return
	}
	if len(active) > 0 {
		wait := pace
		switch debrid.Code(activityErr) {
		case "badId": // /list handles the lookup
			activityErr = nil
		case "floodDetected": // blocked until RetryAt: /list takes over, slowly
			activityErr, wait = nil, 2*time.Minute
		}
		b.activity.schedule(activityErr, wait)
	}
	if listDue && (len(details) > 0 || len(missing) > 0) {
		b.list.schedule(listErr, pace)
	}
	b.note(cmp.Or(activityErr, listErr))
	e.checkStalled(e.Config.Get(), byID, now)
}

// A missing row is only a hint. Confirm all suspect IDs in one account read.
func (it *Item) markMissing(err error) bool {
	switch {
	case debrid.Code(err) == "badId":
		it.missing = 3
	case err == nil:
		it.missing++
	}
	return it.missing >= 3
}

func (e *Engine) dropLost(b *seedbox, dl debrid.Client, missing map[string]*Item, left func(*Item, string) bool) error {
	ctx, cancel := context.WithTimeout(e.ctx, 40*time.Second)
	defer cancel()
	present, err := dl.Seedbox(ctx)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if !slices.Contains(e.boxes, b) {
		return context.Canceled
	}
	for id, it := range missing {
		if left(it, id) {
			continue
		}
		it.missing = 0
		if _, ok := present[id]; ok {
			continue
		}
		if it.Phase == Done || it.Phase == Local && !it.needsURL() {
			it.RemoteID, it.Owned = "", false
			e.save(it)
		} else if it.Phase == Remote || it.Phase == Local {
			e.lost(it)
		}
	}
	return nil
}

// lost adds a torrent that vanished from the seedbox again.
func (e *Engine) lost(it *Item) {
	attempt, service := it.Resubmits+1, e.service(it)
	it.RemoteID, it.Owned = "", false // already gone, never schedule a removal
	msg := "le transfert a disparu de " + service
	if e.tryAnother(it, msg) {
		e.save(it)
		return
	}
	it.resetAccount()
	it.Resubmits = attempt
	if attempt > 2 || len(it.Tried) != 0 || it.FromAccount {
		it.setFailed(FailGone, msg)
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
			msg := fmt.Sprintf("aucune progression sur %s pendant %d min de suivi", e.service(it), int(it.Idle.Minutes()))
			if e.tryAnother(it, msg) {
				e.save(it)
				continue
			}
			it.setFailed(FailStalled, msg)
			e.save(it)
			slog.Warn("transfert abandonné", "nom", it.Name, "raison", it.Error)
			kick(e.kickArr)
		}
	}
}
