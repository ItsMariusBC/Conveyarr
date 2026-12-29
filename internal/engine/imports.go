package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/arr"
)

func clientStatus(ctx context.Context, inst arr.Instance, publicURL, protocol string) (int, string, bool, error) {
	status := inst.ClientStatus
	if protocol == Usenet {
		status = inst.SABStatus
	}
	return status(ctx, arr.Endpoint{URL: publicURL})
}

func blocked(q arr.QueueItem) bool {
	return (q.State == "importBlocked" || q.State == "importPending") && len(q.Reasons()) > 0
}

// Follow the duration of a blocked import, not the age of the download.
func (e *Engine) followBlocked(inst arr.Instance, j arrJob, owned bool) {
	e.mu.Lock()
	set := e.Config.Get()
	it := j.it
	if !e.current(j, inst, set) || e.deleting[it.Hash] {
		e.mu.Unlock()
		return
	}
	it.canResolve = owned && !it.Reported && !it.lost && it.arrError == "" && it.Category == inst.Category
	wait := time.Duration(set.BlockedMinutes) * time.Minute
	enabled := it.canResolve && wait > 0
	if enabled && it.BlockedAt.IsZero() {
		it.BlockedAt = time.Now()
		e.save(it)
	} else if !enabled && !it.BlockedAt.IsZero() {
		it.BlockedAt = time.Time{}
		e.save(it)
	}
	due := enabled && time.Since(it.BlockedAt) >= wait
	e.mu.Unlock()
	if due {
		if err := e.resolveImport(e.ctx, it, true, true, arr.Target{}); err != nil {
			slog.Warn("import bloqué conservé", "app", inst.Name, "err", err)
		}
	}
}

// ResolveImport checks the identity of the transfer shown in the confirmation.
func (e *Engine) ResolveImport(ctx context.Context, hash string, added int64, reject bool) error {
	it := e.item(hash)
	if it == nil || it.AddedAt.Unix() != added {
		return ErrNotFound
	}
	return e.resolveImport(ctx, it, reject, false, arr.Target{})
}

func (e *Engine) resolveImport(ctx context.Context, it *Item, reject, automatic bool, target arr.Target) error {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	set := e.Config.Get()
	e.mu.Lock()
	inst, ok := it.importer(set)
	j := arrJob{it: it, category: it.Category, added: it.attemptStart(), done: it.DoneAt}
	valid := func() bool {
		now := e.Config.Get()
		return ok && inst.SupportsActions() && it.Phase == Done && it.Category == inst.Category && !it.lost && !it.Reported &&
			now.PublicURL == set.PublicURL && e.current(j, inst, now) &&
			(!automatic || now.BlockedMinutes > 0 && !it.BlockedAt.IsZero() && time.Since(it.BlockedAt) >= time.Duration(now.BlockedMinutes)*time.Minute)
	}
	changed := errors.New("le transfert a changé ou son import n’est plus bloqué")
	if !valid() || e.deleting[it.Hash] {
		e.mu.Unlock()
		return changed
	}
	e.deleting[it.Hash] = true // allow the application's removal callback, reserve against another action
	e.mu.Unlock()
	defer func() {
		it.diskMu.Lock()
		defer it.diskMu.Unlock()
		e.mu.Lock()
		delete(e.deleting, it.Hash)
		e.mu.Unlock()
	}()

	protocol := cmp.Or(it.Source, "torrent")
	_, client, connected, err := clientStatus(ctx, inst, set.PublicURL, protocol)
	if err != nil || !connected {
		return fmt.Errorf("vérifie la connexion de %s à Conveyarr", inst.Name)
	}
	check := func() (int, error) {
		queue, err := inst.Queue(ctx)
		if err != nil {
			return 0, fmt.Errorf("impossible de vérifier la file de %s", inst.Name)
		}
		q := queue[it.Hash]
		if !blocked(q) || !q.Reportable(client, protocol, it.AddedAt) {
			return 0, changed
		}
		return q.ID, nil
	}
	id, err := check()
	if err != nil {
		return err
	}
	var files []arr.ImportFile
	if reject {
		if !inst.CanRedownload(ctx, it.Hash, it.AddedAt) {
			return fmt.Errorf("active la recherche automatique dans Réglages > Applications pour %s avant de refuser cette version", inst.Name)
		}
	} else {
		files, err = inst.ImportFiles(ctx, it.Hash, target)
		if err != nil {
			return err
		}
	}
	if current, err := check(); err != nil || current != id {
		return changed
	}
	e.mu.Lock()
	stillValid := valid()
	e.mu.Unlock()
	if !stillValid {
		return changed
	}
	if reject {
		if inst.Blocklist(ctx, id) != nil {
			return fmt.Errorf("%s n’a pas confirmé le refus de cette version", inst.Name)
		}
	} else if err := inst.ManualImport(ctx, files); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.current(j, inst, e.Config.Get()) {
		it.canResolve, it.BlockedAt = false, time.Time{}
		if reject {
			it.Reported = true
		} else {
			it.arrState, it.arrReasons = "importing", nil
		}
		return e.save(it)
	}
	return nil
}
