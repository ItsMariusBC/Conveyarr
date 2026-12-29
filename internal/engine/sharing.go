package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
	"github.com/ItsMariusBC/Conveyarr/internal/torrent"
)

// The modes of a Plan.
const (
	PlanKeep  = "keep"  // until the user removes it
	PlanRatio = "ratio" // until it has shared enough
	PlanHours = "hours" // for some time
)

// Plan is what the user wants for the sharing of one torrent. It goes before
// the settings, and before what the tracker or the application asks for.
type Plan struct {
	Mode  string  `json:"mode,omitempty"` // empty to follow the settings
	Ratio float64 `json:"ratio,omitempty"`
	Hours int     `json:"hours,omitempty"`
	// From starts the hours, or the end of the download if it is zero.
	From time.Time `json:"from,omitzero"`
}

// Check refuses a plan that makes no sense, and drops what its mode ignores.
func (p *Plan) Check() error {
	switch p.Mode {
	case "", PlanKeep:
		*p = Plan{Mode: p.Mode}
	case PlanRatio:
		if !(p.Ratio > 0 && p.Ratio <= 1000) {
			return errors.New("le ratio doit être compris entre 0 et 1000")
		}
		*p = Plan{Mode: p.Mode, Ratio: p.Ratio}
	case PlanHours:
		if p.Hours < 0 || p.Hours > 365*24 {
			return errors.New("la durée de partage doit être comprise entre 0 et 8760 heures")
		}
		*p = Plan{Mode: p.Mode, Hours: p.Hours, From: p.From}
	default:
		return errors.New("fin de partage inconnue")
	}
	return nil
}

// ends reports whether the torrent leaves one day, whatever the settings say.
func (p Plan) ends() bool { return p.Mode == PlanRatio || p.Mode == PlanHours }

func (p Plan) needsSharing() bool { return p.Mode == PlanRatio || p.Mode == PlanHours && p.Hours > 0 }

func (p Plan) end(done time.Time) time.Time {
	if p.From.After(done) {
		done = p.From
	}
	if done.IsZero() {
		return done
	}
	return done.Add(time.Duration(p.Hours) * time.Hour)
}

// due reports whether the torrent may leave its seedbox.
func (b *seedbox) due(r removal, set Settings, ratio float64) bool {
	if !b.canShare() && r.Plan.Mode == "" {
		return set.RemoveRemote
	}
	switch r.Plan.Mode {
	case PlanKeep:
		return false
	case PlanRatio:
		return ratio >= r.Plan.Ratio
	case PlanHours:
		return time.Now().After(r.Plan.end(r.DoneAt))
	}
	if !set.RemoveRemote {
		return false
	}
	enough := set.SeedRatio > 0 && ratio >= set.SeedRatio && !r.DoneAt.IsZero() && time.Now().After(r.After)
	return enough || time.Now().After(r.until(set))
}

// releasePlanned lets finished transfers leave their account before their import
// or their removal, if the user has chosen when.
func (e *Engine) releasePlanned(b *seedbox, set Settings) {
	for _, it := range e.items {
		done := !it.RemoteDoneAt.IsZero() || it.Plan.Mode == PlanHours && it.Plan.Hours == 0
		if it.Account == b.account && it.RemoteID != "" && it.Phase == Done && it.Removing == nil && it.Plan.ends() && done {
			e.releaseRemote(it, set)
			e.save(it)
		}
	}
}

// followSharing reads the torrents now and then, for their ratio and for the
// statistics.
func (e *Engine) followSharing(b *seedbox) { e.listing(e.ctx, b, 10*time.Minute) }

// inventoried is the last list of an account, shared by the interface and the
// ratios: the services block those who ask too often.
type inventoried struct {
	reading  sync.Mutex
	torrents []debrid.Torrent
	err      error
	at       time.Time
	fetched  time.Time            // last list checked for new downloads
	changes  int                  // a list read during a change is already old
	absent   map[string]time.Time // removals whose torrent was not in the list
	sent     map[string]int64     // by each torrent, for the statistics

	stats   *debrid.Stats
	statsAt time.Time
}

func (b *seedbox) ratio(r removal) float64 {
	for _, t := range b.seen.torrents {
		if t.ID == r.ID || r.Hash != "" && strings.EqualFold(t.Hash, r.Hash) {
			return t.Ratio
		}
	}
	return 0
}

// listing returns the torrents of an account as they were less than maxAge ago.
// With an error, they may be older.
func (e *Engine) listing(ctx context.Context, b *seedbox, maxAge time.Duration) ([]debrid.Torrent, error) {
	b.seen.reading.Lock()
	defer b.seen.reading.Unlock()
	e.mu.Lock()
	dl, old, err := b.dl, b.seen.torrents, b.seen.err
	fresh, changes := time.Since(b.seen.at) < maxAge, b.seen.changes
	e.mu.Unlock()
	if fresh {
		return old, err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	rows, err := dl.Torrents(ctx)
	e.mu.Lock()
	defer e.mu.Unlock()
	if b.seen.err = err; b.seen.changes == changes {
		b.seen.at = time.Now()
	}
	if err != nil {
		return b.seen.torrents, err
	}
	b.seen.torrents = rows
	e.countSent(b, rows)
	e.reviewRemovals(b, rows)
	return rows, nil
}

// reviewRemovals notes the torrents that are now complete or have another ID, and
// forgets those that their owner deleted on the website. The others are checked
// when their sharing ends.
func (e *Engine) reviewRemovals(b *seedbox, rows []debrid.Torrent) {
	present, byHash := map[string]bool{}, map[string]debrid.Torrent{}
	for _, t := range rows {
		present[t.ID], byHash[strings.ToLower(t.Hash)] = true, t
	}
	absent, changed := map[string]time.Time{}, false
	for i, r := range e.removals {
		t := byHash[r.Hash]
		if r.Account != b.account || r.Hash == "" || t.ID == "" {
			continue
		}
		if !present[r.ID] { // TorBox gives another one to a torrent that leaves its queue
			e.removals[i].ID, changed = t.ID, true
		}
		if r.Wait && r.DoneAt.IsZero() && remoteComplete(t.Status, t.Percent) {
			e.removals[i].DoneAt, changed = time.Now(), true
		}
	}
	before := len(e.removals)
	e.removals = slices.DeleteFunc(e.removals, func(r removal) bool {
		if r.Account != b.account || r.Plan.Mode != PlanKeep && r.Plan.Mode != PlanRatio || present[r.ID] {
			return false
		}
		since, again := b.seen.absent[r.ID]
		if !again {
			since = time.Now()
		}
		absent[r.ID] = since
		return time.Since(since) > time.Minute
	})
	b.seen.absent = absent
	if changed || len(e.removals) != before {
		e.saveRemovals()
	}
}

// SeedCount counts the finished torrents that Conveyarr leaves on the accounts.
func (e *Engine) SeedCount() int {
	set := e.Config.Get()
	e.mu.Lock()
	defer e.mu.Unlock()
	// One torrent can appear in the queue, the library and a pending removal.
	counted := map[[2]string]bool{}
	for _, it := range e.items {
		if b := e.seedbox(it.Account); b != nil && b.canShare() && it.RemoteID != "" && it.Owned && it.Phase == Done {
			counted[[2]string{it.Account, it.RemoteID}] = true
		}
	}
	for _, r := range e.removals {
		if b := e.seedbox(r.Account); b != nil && b.canShare() && !r.DoneAt.IsZero() && !b.due(r, set, b.ratio(r)) && (set.RemoveRemote || r.Plan.Mode != "") {
			counted[[2]string{r.Account, r.ID}] = true
		}
	}
	for _, s := range e.streams {
		if b := e.seedbox(s.Account); b != nil && b.canShare() && s.State == "" {
			counted[[2]string{s.Account, s.RemoteID}] = true
		}
	}
	return len(counted)
}

// The states of a Shared torrent.
const (
	sharedWaiting     = "waiting" // for its files to be chosen
	sharedPaused      = "paused"
	sharedQueued      = "queued"
	sharedVerifying   = "verifying"
	sharedDownloading = "downloading"
	sharedSharing     = "sharing"
	sharedKept        = "kept" // finished, but the service does not send it
	sharedFailed      = "failed"
)

// Shared is a torrent of an account in use.
type Shared struct {
	Provider       string   `json:"provider"`
	ID             string   `json:"id"`
	Hash           string   `json:"hash"`
	Name           string   `json:"name"`
	Size           int64    `json:"size"`
	State          string   `json:"state"`
	Percent        float64  `json:"percent"`
	Speed          int64    `json:"speed"`
	UpSpeed        int64    `json:"upSpeed"`
	Ratio          float64  `json:"ratio"`
	Uploaded       int64    `json:"uploaded"`
	Peers          int      `json:"peers"`
	Seeds          int      `json:"seeds,omitempty"`
	AddedAt        int64    `json:"addedAt,omitempty"`
	Expires        int64    `json:"expires,omitempty"`
	Cached         bool     `json:"cached"`
	Private        bool     `json:"private"`
	Protected      bool     `json:"protected"`
	Tags           []string `json:"tags"`
	Magnet         string   `json:"magnet"`
	Tracker        string   `json:"tracker,omitempty"`
	TrackerMessage string   `json:"trackerMessage,omitempty"`

	// Transfer is set while it is in the queue of Conveyarr, and Busy while the
	// queue still needs it. Managed torrents leave at the end of their sharing.
	Transfer bool `json:"transfer"`
	Busy     bool `json:"busy"`
	Managed  bool `json:"managed"`
	Plan     Plan `json:"plan"`
	// Until and Goal are the date and the ratio that end the sharing. Required is
	// the date that the tracker or the application asks to respect.
	Until    int64   `json:"until,omitempty"`
	Goal     float64 `json:"goal,omitempty"`
	Required int64   `json:"required,omitempty"`
}

// Box is an account in use, for the page that shows its torrents.
type Box struct {
	ID      string        `json:"id"`
	Actions []string      `json:"actions"`
	Error   string        `json:"error,omitempty"`
	At      int64         `json:"at"`
	Stats   *debrid.Stats `json:"stats,omitempty"`
}

func state(t debrid.Torrent) string {
	switch {
	case t.Failed || t.ErrorCode != 0 || t.ErrorString != "":
		return sharedFailed
	case t.Waiting:
		return sharedWaiting
	case t.Status == debrid.StatusSeeding && t.Percent >= 100:
		return sharedSharing
	case t.Percent >= 100 && t.Status != debrid.StatusVerifying:
		return sharedKept
	case t.Status == debrid.StatusPaused:
		return sharedPaused
	case t.Status == debrid.StatusQueued:
		return sharedQueued
	case t.Status == debrid.StatusVerifying:
		return sharedVerifying
	}
	return sharedDownloading
}

func magnet(t debrid.Torrent) string {
	if t.Hash == "" {
		return t.Magnet
	}
	return cmp.Or(t.Magnet, "magnet:?xt=urn:btih:"+strings.ToLower(t.Hash)+"&dn="+url.QueryEscape(t.Name))
}

func unix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

// owner returns what Conveyarr knows of a torrent: the transfer that uses it, or
// its removal. Both are nil for the user's own torrents.
func (e *Engine) owner(b *seedbox, t debrid.Torrent) (*Item, *removal) {
	hash := strings.ToLower(t.Hash)
	if hash == "" {
		if t.ID == "" {
			return nil, nil
		}
		hash = accountKey(b.account, t.ID)
	}
	if it := e.items[e.resolveHash(hash)]; it != nil && it.Account == b.account && it.RemoteID != "" {
		return it, nil
	}
	for i, r := range e.removals {
		if r.Account == b.account && (r.ID == t.ID || r.Hash != "" && r.Hash == hash) {
			return nil, &e.removals[i]
		}
	}
	return nil, nil
}

func (e *Engine) shared(b *seedbox, t debrid.Torrent, set Settings) Shared {
	s := Shared{
		Provider: b.dl.ID(), ID: t.ID, Hash: strings.ToLower(t.Hash), Name: cmp.Or(t.Name, t.Hash), Size: t.TotalSize, State: state(t), Percent: t.Percent,
		Speed: t.Speed, UpSpeed: t.UpSpeed, Ratio: t.Ratio, Uploaded: uploaded(t), Peers: t.Peers, Seeds: t.Seeds,
		AddedAt: t.Created, Expires: t.Expires, Cached: t.Cached, Private: t.Private, Protected: t.Protected,
		Tags: append([]string{}, t.Tags...), Magnet: magnet(t), Tracker: t.Tracker, TrackerMessage: t.TrackerMessage,
	}
	if e.streaming(b.account, t.ID, t.Hash) {
		s.Managed, s.Busy, s.Plan = true, true, Plan{Mode: PlanKeep}
		return s
	}
	it, r := e.owner(b, t)
	if it != nil {
		s.Size = cmp.Or(s.Size, it.TotalSize)
		s.Transfer, s.Busy, s.Private, s.Plan = true, it.Phase != Done, s.Private || it.Private, it.Plan
		future := removalFor(it, set)
		r = &future
	}
	if r == nil || r.ID == "" {
		return s
	}
	s.Managed, s.Private, s.Plan = true, s.Private || r.Private, r.Plan
	if !b.canShare() {
		s.Until = unix(r.DoneAt)
		return s
	}
	if r.After.After(time.Now()) {
		s.Required = r.After.Unix()
	}
	switch r.Plan.Mode {
	case PlanRatio:
		s.Goal = r.Plan.Ratio
	case PlanHours:
		s.Until = unix(r.Plan.end(r.DoneAt))
	case "":
		if !set.RemoveRemote {
			break
		}
		s.Goal = set.SeedRatio
		if !r.DoneAt.IsZero() {
			s.Until = unix(r.until(set))
		}
	}
	return s
}

// Shared lists every torrent of the accounts in use.
func (e *Engine) Shared(ctx context.Context) ([]Shared, []Box) {
	e.mu.Lock()
	boxes := e.boxesFor("")
	e.mu.Unlock()
	out, status := []Shared{}, make([]Box, len(boxes))
	var wg sync.WaitGroup
	for i, b := range boxes {
		wg.Go(func() {
			rows, err := e.listing(ctx, b, 30*time.Second)
			e.readStats(ctx, b)
			set := e.Config.Get()
			e.mu.Lock()
			defer e.mu.Unlock()
			status[i] = Box{ID: b.dl.ID(), Actions: b.dl.Actions(), At: b.seen.at.Unix(), Stats: b.seen.stats}
			if err != nil {
				status[i].Error = err.Error()
			}
			for _, t := range rows {
				out = append(out, e.shared(b, t, set))
			}
		})
	}
	wg.Wait()
	slices.SortFunc(out, func(a, b Shared) int {
		return cmp.Or(cmp.Compare(b.AddedAt, a.AddedAt), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Provider, b.Provider))
	})
	return out, status
}

func (e *Engine) readStats(ctx context.Context, b *seedbox) {
	b.seen.reading.Lock()
	defer b.seen.reading.Unlock()
	e.mu.Lock()
	dl, fresh := b.dl, time.Since(b.seen.statsAt) < 10*time.Minute
	e.mu.Unlock()
	if fresh {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	stats, err := dl.Stats(ctx)
	e.mu.Lock()
	defer e.mu.Unlock()
	if b.seen.statsAt = time.Now(); err == nil {
		b.seen.stats = &stats
	}
}

// Target is a torrent as the user saw it. The hash tells if its ID has become
// that of another one.
type Target struct {
	Provider string `json:"provider"`
	ID       string `json:"id"`
	Hash     string `json:"hash"`
}

type found struct {
	b  *seedbox
	dl debrid.Client
	t  debrid.Torrent
}

var errLeft = errors.New("ce torrent n'est plus sur le débrideur")

func (e *Engine) find(ctx context.Context, target Target) (found, error) {
	e.mu.Lock()
	boxes := e.boxesFor("")
	n := slices.IndexFunc(boxes, func(b *seedbox) bool { return b.dl.ID() == target.Provider })
	if n < 0 {
		e.mu.Unlock()
		return found{}, errors.New("ce service n'est pas utilisé")
	}
	b := boxes[n]
	dl := b.dl
	e.mu.Unlock()
	rows, err := e.listing(ctx, b, 30*time.Second)
	for _, t := range rows {
		if t.Hash == "" && target.Hash == "" && target.ID == t.ID && t.ID != "" {
			return found{b, dl, t}, nil
		}
		if target.Hash != "" && strings.EqualFold(t.Hash, target.Hash) {
			return found{b, dl, t}, nil // TorBox gives another ID to a torrent that leaves its queue
		}
	}
	return found{}, cmp.Or(err, errLeft)
}

// changed makes the next list a fresh one.
func (e *Engine) changed(b *seedbox) {
	e.mu.Lock()
	b.stale()
	e.mu.Unlock()
}

func (b *seedbox) stale() {
	b.seen.at = time.Time{}
	b.seen.changes++
}

// on runs fn for each target. The errors keep the order of the targets.
func (e *Engine) on(ctx context.Context, targets []Target, fn func(f found) error) []error {
	errs := make([]error, len(targets))
	var changed []*seedbox
	for i, target := range targets {
		f, err := e.find(ctx, target)
		if err == nil {
			err = fn(f)
			changed = append(changed, f.b)
		}
		errs[i] = err
	}
	for _, b := range changed {
		e.changed(b)
	}
	return errs
}

// SetPlan changes the end of the sharing. A torrent that Conveyarr did not add
// only leaves its seedbox if the user asks for it here.
func (e *Engine) SetPlan(ctx context.Context, targets []Target, p Plan) []error {
	return e.on(ctx, targets, func(f found) error {
		if err := p.Check(); err != nil {
			return err
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		if !f.b.canShare() {
			return debrid.ErrUnsupported
		}
		if p.Mode == PlanHours {
			p.From = time.Now()
		}
		it, r := e.owner(f.b, f.t)
		if it != nil {
			before := it.Plan
			it.Plan = p
			if err := e.save(it); err != nil {
				it.Plan = before
				return err
			}
			return nil
		}
		before := slices.Clone(e.removals)
		switch {
		case r != nil && r.Foreign && !p.ends():
			left := *r
			e.removals = slices.DeleteFunc(e.removals, func(o removal) bool { return o == left })
		case r != nil:
			r.Plan = p
		case p.ends():
			var done time.Time
			if remoteComplete(f.t.Status, f.t.Percent) {
				done = time.Now()
			}
			e.removals = append(e.removals, removal{
				Foreign: true, Wait: true, Plan: p, Name: f.t.Name, Size: f.t.TotalSize, ID: f.t.ID, Hash: strings.ToLower(f.t.Hash), Account: f.b.account, Private: f.t.Private, DoneAt: done,
			})
		default:
			return nil // it stays, as the user's other torrents
		}
		if !e.saveRemovals() {
			e.removals = before
			return errors.New("sauvegarde impossible")
		}
		kick(e.kickRemote)
		return nil
	})
}

// hold reserves the changes to an account. The caller must call the function
// returned.
func (e *Engine) hold(ctx context.Context, b *seedbox) (release func(), err error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for {
		e.mu.Lock()
		if !b.mutating {
			b.mutating = true
			e.mu.Unlock()
			return func() {
				e.mu.Lock()
				b.mutating = false
				e.mu.Unlock()
			}, nil
		}
		e.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, errors.New("une autre modification est en cours, réessaie dans un instant")
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// RemoveShared deletes torrents from their account, whoever added them. The
// files already here stay.
func (e *Engine) RemoveShared(ctx context.Context, targets []Target) []error {
	errs := make([]error, len(targets))
	type wanted struct {
		n int
		t debrid.Torrent
	}
	groups := map[*seedbox][]wanted{}
	clients := map[*seedbox]debrid.Client{}
	for i, target := range targets {
		f, err := e.find(ctx, target)
		if err != nil {
			if err != errLeft {
				errs[i] = err
			}
			continue
		}
		e.mu.Lock()
		if e.streaming(f.b.account, f.t.ID, f.t.Hash) {
			errs[i] = errors.New("arrête le streaming de ce titre avant de le retirer")
		} else if it, _ := e.owner(f.b, f.t); it != nil && it.Phase != Done {
			errs[i] = errors.New("il est encore en cours de transfert, supprime-le depuis Transferts")
		} else if err := e.ignoreFetch(f.t.Hash, accountKey(f.b.account, f.t.ID)); err != nil {
			errs[i] = err
		} else {
			groups[f.b], clients[f.b] = append(groups[f.b], wanted{i, f.t}), f.dl
		}
		e.mu.Unlock()
	}
	for b, group := range groups {
		ids := make([]string, len(group))
		for i, w := range group {
			ids[i] = w.t.ID
		}
		gone, err := e.removeNow(ctx, b, clients[b], ids)
		slog.Info("retirés de "+clients[b].Name()+" à ta demande", "nombre", len(gone))
		for _, w := range group {
			if !slices.Contains(gone, w.t.ID) {
				errs[w.n] = cmp.Or(err, errors.New("suppression non confirmée par "+clients[b].Name()))
				continue
			}
			e.mu.Lock()
			e.forget(b, w.t)
			e.mu.Unlock()
		}
		e.changed(b)
	}
	return errs
}

func (e *Engine) removeNow(ctx context.Context, b *seedbox, dl debrid.Client, ids []string) (gone []string, err error) {
	release, err := e.hold(ctx, b)
	if err != nil {
		return nil, err
	}
	defer release()
	e.mu.Lock()
	ids = slices.DeleteFunc(ids, func(id string) bool { return e.streaming(b.account, id, "") })
	e.mu.Unlock()
	if len(ids) == 0 {
		return nil, errors.New("ce titre est en streaming")
	}
	return removeIDs(ctx, dl, ids, nil)
}

func removeIDs(ctx context.Context, dl debrid.Client, ids []string, reviewed map[string]CleanupRow) (gone []string, err error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	gone, err = dl.Remove(ctx, ids...)
	if debrid.Code(err) == "badId" { // one of them has already left
		var present map[string]string
		if present, err = dl.Seedbox(ctx); err != nil {
			return gone, err
		}
		var left []string
		for _, id := range ids {
			if hash, ok := present[id]; ok {
				if reviewed == nil || strings.EqualFold(hash, reviewed[id].hash) {
					left = append(left, id)
				}
			} else if !slices.Contains(gone, id) {
				gone = append(gone, id)
			}
		}
		if len(left) > 0 {
			var more []string
			more, err = dl.Remove(ctx, left...)
			gone = append(gone, more...)
		}
	}
	return gone, err
}

// forget drops what Conveyarr knew of a torrent that has left its account.
func (e *Engine) forget(b *seedbox, t debrid.Torrent) {
	it, r := e.owner(b, t)
	if it != nil && it.Phase == Done {
		it.RemoteID, it.Owned = "", false
		e.save(it)
	}
	if r != nil {
		left := *r
		e.removals = slices.DeleteFunc(e.removals, func(o removal) bool { return o == left })
		e.saveRemovals()
	}
}

// DoShared runs one of the service's own actions.
func (e *Engine) DoShared(ctx context.Context, targets []Target, action string) []error {
	return e.on(ctx, targets, func(f found) error {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return f.dl.Do(ctx, f.t.ID, action)
	})
}

// EditShared changes the name, the tags or the protection of torrents.
func (e *Engine) EditShared(ctx context.Context, targets []Target, change debrid.Edit) []error {
	return e.on(ctx, targets, func(f found) error {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return f.dl.Edit(ctx, f.t.ID, change)
	})
}

// SharedFile is a file of a torrent that stays on its account.
type SharedFile struct {
	ID      string  `json:"id"`
	Path    string  `json:"path"`
	Size    int64   `json:"size"`
	Percent float64 `json:"percent"`
}

func (e *Engine) sharedFiles(ctx context.Context, f found) ([]debrid.File, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ts, err := f.dl.List(ctx, []string{f.t.ID})
	if t := ts[f.t.ID]; (t.IsZip || t.Failed) && t.ErrorString != "" {
		return nil, errors.New(t.ErrorString)
	}
	files, _ := ts[f.t.ID].Files()
	if err == nil && ts[f.t.ID].ID == "" {
		err = errLeft
	}
	return files, err
}

// SharedFiles lists the files of a torrent.
func (e *Engine) SharedFiles(ctx context.Context, target Target) ([]SharedFile, error) {
	f, err := e.find(ctx, target)
	if err != nil {
		return nil, err
	}
	files, err := e.sharedFiles(ctx, f)
	out := make([]SharedFile, len(files))
	for i, x := range files {
		out[i] = SharedFile{x.ID, x.Path, x.Size, x.Percent}
	}
	return out, err
}

// SharedLink returns a direct link to a file, or to a ZIP of all of them. It is
// empty while the service prepares the ZIP.
func (e *Engine) SharedLink(ctx context.Context, target Target, file string) (string, error) {
	f, err := e.find(ctx, target)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var link string
	if file == "" {
		link, err = f.dl.Zip(ctx, f.t.ID)
	} else {
		var files []debrid.File
		if files, err = e.sharedFiles(ctx, f); err != nil {
			return "", err
		}
		n := slices.IndexFunc(files, func(x debrid.File) bool { return x.ID == file && x.URL != "" })
		if n < 0 {
			return "", errors.New("ce fichier n'est pas encore prêt")
		}
		link, err = f.dl.Link(ctx, files[n].URL)
	}
	if err == nil && strings.Contains(link, e.Config.Get().Debrid(target.Provider).Key) {
		return "", errors.New("ce lien contient ta clé API, il n'est pas affiché")
	}
	return link, err
}

// ExportShared returns the name and the content of a .torrent file.
func (e *Engine) ExportShared(ctx context.Context, target Target) (string, []byte, error) {
	f, err := e.find(ctx, target)
	if err != nil {
		return "", nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	file, err := f.dl.Export(ctx, f.t.ID)
	return CleanName(f.t.Name) + ".torrent", file, err
}

// ChooseShared starts a waiting torrent without some of its files.
func (e *Engine) ChooseShared(ctx context.Context, target Target, unwanted []string) error {
	return e.on(ctx, []Target{target}, func(f found) error {
		e.mu.Lock()
		it, _ := e.owner(f.b, f.t)
		e.mu.Unlock()
		if it != nil {
			return errors.New("choisis ses fichiers depuis Transferts")
		}
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return f.dl.Choose(ctx, f.t.ID, unwanted)
	})[0]
}

// Fetch downloads torrents of an account to this server.
func (e *Engine) Fetch(ctx context.Context, targets []Target, category string) []error {
	return e.on(ctx, targets, func(f found) error {
		link := magnet(f.t)
		if link == "" {
			return debrid.ErrUnsupported
		}
		_, err := e.Add(AddRequest{Magnet: link, Category: category, Provider: f.dl.ID()})
		return err
	})
}

// Share adds a torrent to an account without downloading it here. It returns
// its hash.
func (e *Engine) Share(ctx context.Context, r AddRequest) (string, error) {
	var meta torrent.Meta
	var err error
	if r.File != nil {
		meta, err = torrent.ParseFile(r.File)
	} else {
		meta, err = torrent.ParseMagnet(r.Magnet)
	}
	if err != nil {
		return "", &RejectError{Msg: err.Error()}
	}
	if err := r.Plan.Check(); err != nil {
		return "", err
	}
	set := e.Config.Get()
	var cached []string
	if set.Together && r.Provider == "" && !meta.Private {
		cached = e.cacheHint(ctx, meta.Hash)
	}
	e.mu.Lock()
	if e.items[meta.Hash] != nil {
		e.mu.Unlock()
		return "", errors.New("ce torrent est déjà dans les transferts")
	}
	if r.Plan.Mode == "" && set.RemoveRemote && set.SeedHours == 0 {
		r.Plan.Mode = PlanKeep // the settings would remove it at once
	}
	// Pick the first service for a private tracker only after filtering by capability.
	it := &Item{Hash: meta.Hash, Want: r.Provider}
	accounts := e.choose(it, set, cached)
	refused := e.nextFree(it, nil).Message
	if len(accounts) == 0 {
		e.mu.Unlock()
		return "", errors.New(cmp.Or(refused, "aucun débrideur configuré"))
	}
	accounts = slices.DeleteFunc(accounts, func(b *seedbox) bool { return !b.canShare() })
	e.mu.Unlock()
	if len(accounts) == 0 {
		return "", debrid.ErrUnsupported
	}
	for i, b := range accounts {
		if err = e.shareOn(ctx, b, r, meta, set); err == nil || meta.Private || i == len(accounts)-1 || !anotherMayAccept(err) {
			break
		}
	}
	return meta.Hash, err
}

func (e *Engine) shareOn(ctx context.Context, b *seedbox, r AddRequest, meta torrent.Meta, set Settings) error {
	release, err := e.hold(ctx, b)
	if err != nil {
		return err
	}
	defer release()
	e.mu.Lock()
	dl := b.dl
	e.mu.Unlock()
	_, known, err := e.inventory(dl, meta.Hash)
	if err != nil {
		return err
	}
	if known != "" {
		return fmt.Errorf("ce torrent est déjà sur %s", dl.Name())
	}
	// A timeout may leave a shared torrent behind without a removal record.
	if err := e.ignoreFetch(meta.Hash, meta.HashV2); err != nil {
		return err
	}
	add, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	t, err := dl.Add(add, debrid.Request{Hash: meta.Hash, Name: CleanName(cmp.Or(meta.Name, meta.Hash)), Magnet: r.Magnet, File: r.File, CachedOnly: set.CachedOnly, Seed: true})
	e.mu.Lock()
	defer e.mu.Unlock()
	b.stale()
	b.note(err)
	if err != nil {
		switch debrid.Code(err) {
		case "maxTorrent", "maxData", "maxTransfer":
			e.limited(b, err)
		}
		return err
	}
	kept := removal{Wait: true, Plan: r.Plan, Name: cmp.Or(meta.Name, t.Name, meta.Hash), Size: cmp.Or(meta.Size, t.TotalSize), ID: t.ID, Hash: meta.Hash, Account: b.account, Private: meta.Private}
	if remoteComplete(t.Status, t.Percent) {
		kept.DoneAt = time.Now()
	}
	kept.extend(set)
	slog.Info("ajouté sur "+dl.Name()+" pour le partage seulement", "nom", kept.Name)
	if !e.queueRemoval(kept) {
		return errors.New("torrent ajouté, mais son suivi n'a pas pu être enregistré")
	}
	return nil
}

// Real-Debrid may only get the metadata or prepare an archive after Add.
// Called with mu held, like submitTo.
func (e *Engine) selectRemote(dl debrid.Client, it *Item, t debrid.Torrent, left func(*Item, string) bool) error {
	it.Private = it.Private || t.Private
	e.mu.Unlock()
	ctx, cancel := context.WithTimeout(e.ctx, 30*time.Second)
	err := dl.Choose(ctx, t.ID, nil)
	cancel()
	e.mu.Lock()
	if left(it, t.ID) {
		return nil
	}
	switch {
	case err == nil:
		it.Reselected = t.IsZip
		it.notice = ""
	case debrid.Code(err) == "infringingFile" || debrid.Code(err) == "notAddTorrent":
		e.remoteRejected(it, err.Error())
		err = nil
	default:
		it.notice = err.Error()
	}
	e.save(it)
	return err
}

// ChooseFiles starts a transfer that waited for its files to be chosen.
func (e *Engine) ChooseFiles(ctx context.Context, hash string, wanted []string) error {
	e.mu.Lock()
	it := e.items[strings.ToLower(hash)]
	var b *seedbox
	if it != nil {
		b = e.seedbox(it.Account)
	}
	if it == nil || !it.Choosing || b == nil || it.Removing != nil {
		e.mu.Unlock()
		return errors.New("ce transfert n'attend pas de choix")
	}
	var unwanted []string
	for _, f := range it.Files {
		if !slices.Contains(wanted, f.Path) {
			unwanted = append(unwanted, f.ID)
		}
	}
	if it.Incomplete || len(unwanted) == len(it.Files) {
		empty := len(it.Files) > 0 && !it.Incomplete
		e.mu.Unlock()
		if empty {
			return errors.New("choisis au moins un fichier")
		}
		return errors.New("la liste des fichiers n'est pas encore connue")
	}
	dl, id, waiting := b.dl, it.RemoteID, it.Waiting
	e.mu.Unlock()
	if waiting {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if err := dl.Choose(ctx, id, unwanted); err != nil {
			return err
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.items[it.Hash] != it || it.RemoteID != id {
		return ErrNotFound
	}
	it.Choosing, it.Waiting, it.Wanted = false, false, slices.Clone(wanted)
	it.notice, it.advancedAt = "", time.Now()
	for _, f := range it.Files {
		f.Skip = !f.Done && !slices.Contains(wanted, f.Path)
	}
	b.activity.soon()
	b.list.soon()
	b.stale()
	kick(e.kickRemote)
	return e.save(it)
}

// round keeps two decimals, as the services do.
func round(v float64) float64 { return math.Round(v*100) / 100 }
