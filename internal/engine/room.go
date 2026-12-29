package engine

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

const (
	// roomPatience leaves out the torrents that only pass through the queue.
	roomPatience = 15 * time.Second
	// roomPause follows a place that did not help the transfers that waited:
	// ending other sharings would not either.
	roomPause = 6 * time.Hour
)

// waiting returns the transfers that need a place on this account.
func (e *Engine) waiting(b *seedbox, set Settings) []string {
	var out []string
	for _, it := range e.items {
		if it.Paused || it.busy || it.Removing != nil {
			continue
		}
		queued := it.Phase == Remote && it.Account == b.account && it.remoteStatus == debrid.StatusQueued
		refused := it.Phase == Pending && b.full() && b.quota.Place && (it.Want == "" || it.Want == b.dl.ID()) && len(e.choose(it, set, nil)) == 0
		if queued || refused {
			out = append(out, it.Hash)
		}
	}
	return out
}

// makeRoom ends the sharing of one torrent when a transfer waits for a place,
// and only goes on if that helped.
func (e *Engine) makeRoom(b *seedbox) {
	set := e.Config.Get()
	e.mu.Lock()
	waiting := e.waiting(b, set)
	if len(waiting) == 0 {
		b.waitingSince = time.Time{}
		e.mu.Unlock()
		return
	}
	if b.waitingSince.IsZero() {
		b.waitingSince = time.Now()
	}
	helped := slices.ContainsFunc(b.roomFor, func(hash string) bool { return !slices.Contains(waiting, hash) })
	patient, dl := time.Since(b.waitingSince) < roomPatience, b.dl
	coming := b.roomFor != nil && !helped && time.Until(b.nextRoom) > roomPause-3*time.Minute
	try := set.MakeRoom && set.RemoveRemote && b.canShare() && !b.mutating && (helped || time.Now().After(b.nextRoom))
	e.mu.Unlock()
	if patient || coming {
		return
	}
	if try {
		name := e.freePlace(b, dl, set)
		e.mu.Lock()
		b.roomFor, b.nextRoom = nil, time.Now().Add(2*time.Minute)
		if name != "" {
			b.roomFor, b.nextRoom = waiting, time.Now().Add(roomPause)
			if b.quota.Place {
				b.quota = rejection{}
				e.saveQuota(b)
				b.note(nil)
			}
			for _, hash := range waiting {
				if it := e.items[hash]; it != nil && it.Phase == Pending {
					it.nextTry = time.Time{}
				}
			}
			e.mu.Unlock()
			kick(e.kickSubmit)
			slog.Info("place libérée sur "+dl.Name()+" pour un transfert", "partage arrêté", name)
			text := "Torrent retiré de " + dl.Name()
			if slices.Contains(dl.Actions(), debrid.Stop) {
				text = "Partage arrêté sur " + dl.Name()
			}
			e.tell(AlertShared, text+" pour laisser passer un transfert", name)
			return
		}
		e.mu.Unlock()
	}
	text := "1 transfert attend une place"
	if len(waiting) > 1 {
		text = fmt.Sprintf("%d transferts attendent une place", len(waiting))
	}
	e.tellOnce("full:"+b.account, 20*time.Hour, AlertFull, dl.Name()+" est plein, "+text)
}

// freePlace returns the name of the torrent that gave its place, if any.
func (e *Engine) freePlace(b *seedbox, dl debrid.Client, set Settings) string {
	rows, err := e.listing(e.ctx, b, time.Minute)
	if err != nil {
		return ""
	}
	stop := slices.Contains(dl.Actions(), debrid.Stop)
	if !stop {
		// The torrent would be lost for nothing if only downloads take a place.
		ctx, cancel := context.WithTimeout(e.ctx, 20*time.Second)
		defer cancel()
		limits, err := dl.Limits(ctx)
		downloads := 0
		for _, t := range rows {
			if t.Percent < 100 {
				downloads++
			}
		}
		if err != nil || int(limits["activeTransferCount"].Current) <= downloads {
			return ""
		}
	}
	e.mu.Lock()
	t, ok := e.mostShared(b, rows, set, stop)
	e.mu.Unlock()
	if !ok {
		return ""
	}
	if stop {
		release, holdErr := e.hold(e.ctx, b)
		if holdErr != nil {
			return ""
		}
		ctx, cancel := context.WithTimeout(e.ctx, 30*time.Second)
		err = dl.Do(ctx, t.ID, debrid.Stop)
		cancel()
		release()
	} else {
		var gone []string
		if gone, err = e.removeNow(e.ctx, b, dl, []string{t.ID}); slices.Contains(gone, t.ID) {
			err = nil
			e.mu.Lock()
			e.forget(b, t)
			e.mu.Unlock()
		}
	}
	e.changed(b)
	if err != nil {
		slog.Warn("place non libérée sur "+dl.Name(), "nom", t.Name, "err", err)
		return ""
	}
	return withRatio(t.Name, t.Ratio)
}

// mostShared returns the torrent with the best ratio among those that Conveyarr
// added, that follow the settings and that owe nothing to a tracker. A service
// that can only delete keeps those still in the list of transfers.
func (e *Engine) mostShared(b *seedbox, rows []debrid.Torrent, set Settings, stop bool) (best debrid.Torrent, ok bool) {
	var since time.Time
	for _, t := range rows {
		if state(t) != sharedSharing || e.streaming(b.account, t.ID, t.Hash) {
			continue
		}
		it, r := e.owner(b, t)
		switch {
		case it != nil && it.Phase == Done && it.Owned && stop:
			own := removalFor(it, set)
			r = &own
		case it != nil || r == nil || e.needed(*r):
			continue
		}
		if r.ID == "" || r.Foreign || r.Plan.Mode != "" || r.DoneAt.IsZero() {
			continue
		}
		owed := *r
		owed.Private = owed.Private || t.Private
		owed.extend(set)
		if time.Now().Before(owed.After) {
			continue
		}
		if !ok || t.Ratio > best.Ratio || t.Ratio == best.Ratio && r.DoneAt.Before(since) {
			best, since, ok = t, r.DoneAt, true
		}
	}
	return best, ok
}

func withRatio(name string, ratio float64) string {
	if ratio <= 0 {
		return name
	}
	return name + " (ratio " + strings.Replace(fmt.Sprintf("%.2f", ratio), ".", ",", 1) + ")"
}
