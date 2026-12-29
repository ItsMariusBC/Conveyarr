package engine

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

type sharing struct {
	Private bool
	Minutes int
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func (r *removal) extend(set Settings) {
	if r.Private {
		r.SeedMinutes = max(r.SeedMinutes, set.SeedPrivateHours*60)
	}
	if r.SeedMinutes > 0 && !r.DoneAt.IsZero() {
		const maxMinutes = (1<<63 - 1) / time.Minute
		r.After = later(r.After, r.DoneAt.Add(min(time.Duration(r.SeedMinutes), maxMinutes)*time.Minute))
	}
}

// until returns when the torrent may leave its seedbox. A shorter general
// setting applies at once, what a tracker requires only grows.
func (r removal) until(set Settings) time.Time {
	if r.DoneAt.IsZero() {
		return r.After
	}
	return later(r.After, r.DoneAt.Add(time.Duration(set.SeedHours)*time.Hour))
}

func removalFor(it *Item, set Settings) removal {
	if it.Account == "" || !it.Plan.ends() && (!it.Owned || !set.RemoveRemote) {
		return removal{}
	}
	total, _ := it.size()
	r := removal{RemoteHash: it.RemoteHash, Foreign: !it.Owned, Plan: it.Plan, Name: it.Name, Size: total, ID: it.RemoteID, Hash: it.Hash, Account: it.Account, Private: it.Private, SeedMinutes: it.SeedMinutes, DoneAt: it.RemoteDoneAt, After: it.KeepUntil}
	r.extend(set)
	return r
}

// wasShared leaves out the torrents that leave as soon as they are complete.
func (r removal) wasShared(set Settings) bool {
	if r.DoneAt.IsZero() || r.Plan.Mode == PlanHours && r.Plan.Hours == 0 {
		return false
	}
	return r.Plan.Mode != "" || set.SeedHours > 0 || r.After.After(r.DoneAt)
}

func withRemoval(queue []removal, r removal) []removal {
	if r.ID == "" {
		return queue
	}
	for i, old := range queue {
		if old.ID == r.ID && old.Account == r.Account {
			r.After = later(r.After, old.After)
			r.DoneAt = later(r.DoneAt, old.DoneAt)
			r.Private = r.Private || old.Private
			r.SeedMinutes = max(r.SeedMinutes, old.SeedMinutes)
			r.Foreign = r.Foreign && old.Foreign
			if r.Plan.Mode == "" {
				r.Plan = old.Plan
			}
			queue = slices.Clone(queue)
			queue[i] = r
			return queue
		}
	}
	return append(queue, r)
}

func (e *Engine) queueRemoval(r removal) bool {
	if r.ID == "" {
		return false
	}
	e.removals = withRemoval(e.removals, r)
	if !e.saveRemovals() {
		return false
	}
	kick(e.kickRemote)
	return true
}

func (e *Engine) releaseRemote(it *Item, set Settings) {
	if !e.streaming(it.Account, it.RemoteID, it.Hash) && e.items[it.Hash] == it && e.queueRemoval(removalFor(it, set)) {
		it.RemoteID, it.Owned = "", false
	}
}

func (e *Engine) saveRemovals() bool {
	if err := e.db.PutMeta("removalQueue", e.removals); err != nil {
		slog.Error("sauvegarde des retraits impossible", "err", err)
		return false
	}
	return true
}

func (e *Engine) needed(r removal) bool {
	if e.streaming(r.Account, r.ID, r.Hash) {
		return true
	}
	for _, it := range e.items {
		if it.RemoteID == r.ID && it.Account == r.Account || it.Hash == r.Hash && !it.Imported && !(it.Phase == Done && r.Plan.ends()) {
			return true
		}
	}
	return false
}

func (e *Engine) runRemovals(b *seedbox) {
	if b.source == "" {
		e.followSharing(b)
	}
	e.mu.Lock()
	set := e.Config.Get()
	if b.mutating || time.Now().Before(b.nextRemoval) {
		e.mu.Unlock()
		return
	}
	e.releasePlanned(b, set)
	var ids []string
	sent := map[string]removal{}
	changed := false
	for i, r := range e.removals {
		if r.Account == "" || r.Account != b.account || r.Hash == "" {
			continue
		}
		e.removals[i].extend(set)
		changed = changed || r != e.removals[i]
		if b.due(e.removals[i], set, b.ratio(r)) && !e.needed(r) {
			ids = append(ids, r.ID)
			sent[r.ID] = e.removals[i]
		}
	}
	if changed {
		e.saveRemovals()
	}
	if len(ids) == 0 {
		e.mu.Unlock()
		return
	}
	b.mutating = true
	dl := b.dl
	e.mu.Unlock()

	ctx, cancel := context.WithTimeout(e.ctx, 30*time.Second)
	defer cancel()
	// The last wanted file may have arrived long before the whole torrent.
	ts, err := dl.List(ctx, ids)
	var confirmed []string
	if err == nil {
		e.mu.Lock()
		if !slices.Contains(e.boxes, b) {
			e.mu.Unlock()
			return
		}
		set = e.Config.Get()
		ids = ids[:0]
		for i, r := range e.removals {
			if r.Account != b.account || sent[r.ID] != r {
				continue
			}
			delete(sent, r.ID)
			if e.needed(r) {
				continue
			}
			t := ts[r.ID]
			expected := r.Hash
			if b.source != "" {
				expected = r.RemoteHash
			}
			if !strings.EqualFold(t.Hash, expected) || expected == "" {
				slog.Warn("transfert conservé sur "+dl.Name()+", empreinte non confirmée", "id", r.ID)
				b.nextRemoval = time.Now().Add(time.Minute)
				continue
			}
			r.ID = t.ID // TorBox gives another one to a torrent that leaves its queue
			if r.DoneAt.IsZero() && remoteComplete(t.Status, t.Percent) {
				r.DoneAt = time.Now()
			}
			r.extend(set)
			e.removals[i] = r
			if !b.due(r, set, t.Ratio) {
				continue
			}
			if b.canShare() && (r.Wait && r.DoneAt.IsZero() || (set.SeedHours > 0 || r.Plan.Hours > 0) && r.DoneAt.IsZero() && t.Percent >= 100 && t.ErrorCode == 0 || r.SeedMinutes > 0 && r.DoneAt.IsZero() && (t.Percent >= 100 || t.SrvMaint || t.ErrorCode != 0 || t.Status != debrid.StatusDownloading && t.Status != debrid.StatusQueued && t.Status != debrid.StatusVerifying)) {
				b.nextRemoval = time.Now().Add(time.Minute)
				continue
			}
			sent[r.ID] = r
			ids = append(ids, r.ID)
		}
		saved := e.saveRemovals()
		e.mu.Unlock()
		if saved && len(ids) > 0 {
			ts = nil
			confirmed, err = dl.Remove(ctx, ids...)
		}
	}
	if debrid.Code(err) == "badId" {
		var present map[string]string
		if present, err = dl.Seedbox(ctx); err == nil {
			for _, id := range ids {
				// The list may have found it under another ID.
				if _, ok := present[id]; !ok && ts[id].ID == "" {
					confirmed = append(confirmed, id)
				}
			}
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	b.mutating = false
	b.stale()
	if !slices.Contains(e.boxes, b) {
		return
	}
	var ended []string
	e.removals = slices.DeleteFunc(e.removals, func(r removal) bool {
		if sent[r.ID] != r || !slices.Contains(confirmed, r.ID) {
			return false
		}
		delete(sent, r.ID)
		if b.canShare() && r.wasShared(set) {
			ended = append(ended, withRatio(cmp.Or(r.Name, r.Hash), b.ratio(r)))
		}
		return true
	})
	if len(ended) > 0 {
		e.tell(AlertShared, "Partage terminé sur "+dl.Name(), ended...)
	}
	if err != nil || len(sent) > 0 {
		slog.Warn("retraits sur "+dl.Name()+" non confirmés, nouvel essai dans une minute", "nombre", len(sent), "err", err)
		b.nextRemoval = time.Now().Add(time.Minute)
	}
	e.saveRemovals()
}
