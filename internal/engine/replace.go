package engine

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/arr"
)

// Keep the application's download ID even after the removal callback.
type importSource struct {
	AppID string
	Hash  string
	Added time.Time

	Started     time.Time  `json:",omitzero"`
	Target      arr.Target `json:",omitzero"`
	Fingerprint string     `json:",omitempty"`
	Next        string     `json:",omitempty"`
	Requested   time.Time  `json:",omitzero"`
}

func (r Record) application(set Settings) (arr.Instance, bool) {
	if r.Source == Usenet && !set.UsenetEnabled() && !r.replacing() {
		return arr.Instance{}, false
	}
	if r.Result == "imported" && r.Import != nil && r.Import.Hash != "" {
		for _, i := range set.Arrs {
			if i.ID == r.Import.AppID && i.SupportsActions() {
				return i, true
			}
		}
	}
	return arr.Instance{}, false
}

func (e *Engine) history() []Record {
	out := []Record{}
	e.db.EachHistory(func(id uint64, raw []byte) {
		var rec Record
		if json.Unmarshal(raw, &rec) == nil {
			rec.ID = id
			out = append(out, rec)
		}
	})
	return out
}

// History exposes the action only for records we can still link to an application.
func (e *Engine) History() []Record {
	out := e.history()
	set := e.Config.Get()
	for n, r := range out {
		if _, ok := r.application(set); !ok {
			out[n].ID = 0
		}
		out[n].Import = nil
	}
	return out
}

func (r Record) replacing() bool {
	return r.Replacement == "searching" || r.Replacement == "downloading" || r.Replacement == "importing"
}

func (e *Engine) Replace(id uint64) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range e.history() {
		if r.ID != id {
			continue
		}
		if _, ok := r.application(e.Config.Get()); !ok {
			break
		}
		if r.replacing() || r.Replacement == "replaced" {
			return errors.New("un remplacement a déjà été demandé")
		}
		r.Replacement, r.ReplacementError = "searching", ""
		r.Import = &importSource{AppID: r.Import.AppID, Hash: r.Import.Hash, Added: r.Import.Added, Started: time.Now()}
		if err := e.db.UpdateHistory(id, r); err != nil {
			return err
		}
		e.wg.Go(func() { e.trackReplacement(r) })
		return nil
	}
	return errors.New("impossible de retrouver l’application de cet import")
}

func (e *Engine) resumeReplacements() {
	for _, r := range e.history() {
		if r.replacing() {
			e.wg.Go(func() { e.trackReplacement(r) })
		}
	}
}

func (e *Engine) trackReplacement(r Record) {
	for r.replacing() && e.ctx.Err() == nil {
		prev := r.Replacement
		err := e.replaceStep(&r)
		if e.ctx.Err() != nil {
			return
		}
		if err != nil {
			r.Replacement, r.ReplacementError = "failed", err.Error()
		}
		if r.Replacement != prev {
			if err := e.db.UpdateHistory(r.ID, r); err != nil {
				slog.Error("remplacement non enregistré", "err", err)
				return
			}
		}
		if r.replacing() {
			select {
			case <-e.ctx.Done():
				return
			case <-time.After(10 * time.Second):
			}
		}
	}
}

func (e *Engine) replaceStep(r *Record) error {
	set := e.Config.Get()
	inst, ok := r.application(set)
	if !ok {
		return errors.New("application retirée entre-temps")
	}
	src := r.Import
	if src.Next == "" {
		return e.searchReplacement(r, inst, set)
	}
	e.mu.Lock()
	it := e.items[src.Next]
	if it != nil {
		owner, tracked := it.importer(set)
		if !tracked || owner != inst || it.Source != r.Source || it.AddedAt.Before(src.Started.Add(-time.Minute)) || it.Phase == Failed {
			e.mu.Unlock()
			return errors.New("nouveau téléchargement en échec ou suivi par un autre client")
		}
		if it.Phase != Done {
			e.mu.Unlock()
			return nil
		}
		if !it.Imported && it.canResolve && r.Replacement == "downloading" {
			if !it.published() {
				e.mu.Unlock()
				return errors.New("fichier de remplacement absent ou incomplet")
			}
			e.mu.Unlock()
			// A restart after submission must not cause another forced import.
			r.Replacement, src.Requested = "importing", time.Now()
			if err := e.db.UpdateHistory(r.ID, r); err != nil {
				return err
			}
			return e.resolveImport(e.ctx, it, false, false, src.Target)
		}
	}
	e.mu.Unlock()
	imported, err := inst.Imported(e.ctx, src.Next, src.Started)
	if imported {
		r.Replacement = "replaced"
		return nil
	}
	if errors.Is(err, arr.ErrPartial) {
		if time.Since(src.Requested) <= 5*time.Minute {
			return nil
		}
		return err
	}
	if err == nil && (it == nil && time.Since(src.Requested) > 2*time.Minute || r.Replacement == "importing" && time.Since(src.Requested) > 5*time.Minute) {
		return fmt.Errorf("import de la nouvelle version à vérifier dans %s", inst.Name)
	}
	return nil
}

func (e *Engine) searchReplacement(r *Record, inst arr.Instance, set Settings) error {
	src := r.Import
	ctx := e.ctx
	protocol := cmp.Or(r.Source, "torrent")
	clientID, client, connected, err := clientStatus(ctx, inst, set.PublicURL, protocol)
	if err != nil || !connected || client == "" {
		return fmt.Errorf("vérifie la connexion de %s à Conveyarr", inst.Name)
	}
	if src.Fingerprint == "" {
		old, err := inst.Original(ctx, src.Hash, src.Added, client)
		if err != nil {
			return err
		}
		src.Target = old.Target
		if !old.Blocked {
			if err := inst.MarkFailed(ctx, old.GrabID); err != nil {
				return err
			}
		}
		if running, err := inst.Searching(ctx, old.Target); err != nil || running {
			return err
		}
		// Prefer a new grab already made by the application after the failure.
		src.Next, err = inst.Grabbed(ctx, src.Target, src.Hash, client, src.Started, "")
		if err != nil {
			return err
		}
		if src.Next == "" {
			choice, err := inst.Alternative(ctx, old, protocol)
			if err != nil {
				return err
			}
			if choice.GUID == "" {
				r.Replacement = "empty"
				return nil
			}
			if now, ok := r.application(e.Config.Get()); !ok || now != inst {
				return errors.New("application modifiée entre-temps")
			}
			src.Fingerprint, src.Requested = choice.Fingerprint(), time.Now()
			if err := e.db.UpdateHistory(r.ID, *r); err != nil {
				return err
			}
			if err := inst.Grab(ctx, choice, clientID); err != nil {
				return err
			}
		}
	}
	if src.Next == "" {
		src.Next, err = inst.Grabbed(ctx, src.Target, src.Hash, client, src.Requested, src.Fingerprint)
		if err != nil {
			return err
		}
		if src.Next == "" {
			if time.Since(src.Requested) > 2*time.Minute {
				return fmt.Errorf("téléchargement à vérifier dans %s", inst.Name)
			}
			return nil
		}
	}
	r.Replacement, src.Requested = "downloading", time.Now()
	return nil
}
