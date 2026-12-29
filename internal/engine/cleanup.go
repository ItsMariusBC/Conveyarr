package engine

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/arr"
	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
	"github.com/ItsMariusBC/Conveyarr/internal/torrent"
)

// Cleanup binds the selection to the account and torrents actually reviewed.
type Cleanup struct {
	ID   string       `json:"id"`
	Rows []CleanupRow `json:"rows"`

	apps []arr.Instance
}

type CleanupRow struct {
	Name     string `json:"name"`
	Provider string `json:"provider"`
	Reason   string `json:"reason"`
	Eligible bool   `json:"eligible"`

	box      *seedbox
	id, hash string
	created  int64
}

// candidate runs under mu. A private torrent's creation date cannot prove
// when it finished downloading.
func (e *Engine) candidate(b *seedbox, t debrid.Torrent, set Settings) (CleanupRow, bool) {
	hash, err := torrent.NormalizeHash(t.Hash)
	row := CleanupRow{Name: cmp.Or(t.Name, hash, "Sans nom"), Provider: b.dl.ID(), box: b, id: t.ID, hash: hash, created: t.Created}
	if e.usesTorrent(b, hash, t.ID) || t.Waiting || !remoteComplete(t.Status, t.Percent) && !t.Failed {
		return row, false
	}
	var saved sharing
	switch {
	case err != nil || t.ID == "":
		row.Reason = "Empreinte ou identifiant inconnu."
	case t.Protected:
		row.Reason = "Torrent protégé sur ton compte."
	case t.SrvMaint || t.ErrorCode != 0 || t.ErrorString != "":
		row.Reason = "État incertain sur le débrideur."
	default:
		if _, err := e.db.GetMeta("sharing:"+hash, &saved); err != nil {
			row.Reason = "Durée de partage inconnue."
			break
		}
		var owed removal
		if _, r := e.owner(b, t); r != nil {
			owed = *r
		}
		owed.Private = owed.Private || saved.Private || t.Private
		owed.SeedMinutes = max(owed.SeedMinutes, saved.Minutes)
		owed.extend(set)
		switch {
		case owed.After.After(time.Now()) || owed.SeedMinutes > 0 && owed.DoneAt.IsZero():
			row.Reason = "La durée minimale de partage reste à vérifier."
			if owed.Private {
				row.Reason = "Torrent privé, durée minimale de partage à respecter."
			}
		case owed.Plan.Mode != "" && !b.due(owed, set, t.Ratio):
			row.Reason = "Tu as choisi de poursuivre le partage."
		}
	}
	return row, true
}

// Check every importer. One remaining episode vetoes the whole pack.
func checkLibrary(ctx context.Context, apps []arr.Instance, rows []CleanupRow) []CleanupRow {
	if len(rows) == 0 {
		return rows
	}
	unknown := "Aucune application d’import configurée."
	used := map[string]bool{}
	absent, doubt := map[string]string{}, map[string]string{}
	for _, app := range apps {
		if !app.Imports() {
			continue
		}
		unknown = "Empreinte inconnue des applications."
		queue, err := app.Queue(ctx)
		checked := map[string]bool{}
		for _, row := range rows {
			h := row.hash
			if h == "" || used[h] || checked[h] {
				continue
			}
			checked[h] = true
			if err != nil {
				doubt[h] = "Vérification impossible dans " + app.Name + "."
				continue
			}
			if _, ok := queue[h]; ok {
				used[h] = true
				continue
			}
			state, err := app.LibraryFiles(ctx, h)
			switch {
			case err != nil:
				doubt[h] = "Vérification incomplète dans " + app.Name + "."
			case state == arr.Present:
				used[h] = true
			case state == arr.Replaced:
				absent[h] = "Fichier remplacé par une autre version dans " + app.Name + "."
			case state == arr.Missing && absent[h] == "":
				absent[h] = app.Name + " connaît cette empreinte et ne trouve aucun fichier."
			}
		}
	}
	out := rows[:0]
	for _, row := range rows {
		if used[row.hash] {
			continue
		}
		row.Reason = cmp.Or(row.Reason, doubt[row.hash])
		row.Eligible = row.Reason == "" && absent[row.hash] != ""
		row.Reason = cmp.Or(row.Reason, absent[row.hash], unknown)
		out = append(out, row)
	}
	return out
}

func (e *Engine) PreviewCleanup(ctx context.Context) (*Cleanup, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	e.mu.Lock()
	boxes := slices.Clone(e.boxes)
	e.mu.Unlock()
	set := e.Config.Get()
	p := &Cleanup{ID: RandomToken(12), Rows: []CleanupRow{}, apps: set.Arrs}
	for _, b := range boxes {
		ts, err := e.listing(ctx, b, 30*time.Second)
		if err != nil {
			return nil, errors.New("liste du compte indisponible, réessaie plus tard")
		}
		e.mu.Lock()
		for _, t := range ts {
			if row, ok := e.candidate(b, t, set); ok {
				p.Rows = append(p.Rows, row)
			}
		}
		e.mu.Unlock()
	}
	p.Rows = checkLibrary(ctx, p.apps, p.Rows)
	e.mu.Lock()
	e.cleanup = p
	e.mu.Unlock()
	return p, nil
}

var errPreview = errors.New("la sélection a changé, relance l’aperçu")

func (e *Engine) ConfirmCleanup(ctx context.Context, id string, selection []int) (int, error) {
	e.mu.Lock()
	p := e.cleanup
	if p == nil || p.ID != id || len(selection) == 0 || !slices.Equal(p.apps, e.Config.Get().Arrs) {
		e.mu.Unlock()
		return 0, errPreview
	}
	e.cleanup = nil
	e.mu.Unlock()
	var rows []CleanupRow
	seen := map[int]bool{}
	for _, i := range selection {
		if i < 0 || i >= len(p.Rows) || !p.Rows[i].Eligible || seen[i] {
			return 0, errPreview
		}
		seen[i] = true
		row := p.Rows[i]
		row.Reason = ""
		rows = append(rows, row)
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	rows = checkLibrary(ctx, p.apps, rows)
	if len(rows) != len(selection) || slices.ContainsFunc(rows, func(row CleanupRow) bool { return !row.Eligible }) {
		return 0, errPreview
	}
	groups := map[*seedbox]map[string]CleanupRow{}
	for _, row := range rows {
		if groups[row.box] == nil {
			groups[row.box] = map[string]CleanupRow{}
		}
		groups[row.box][row.id] = row
	}
	count := 0
	for b, group := range groups {
		n, err := e.cleanAccount(ctx, b, group, p.apps)
		count += n
		if err != nil {
			return count, err
		}
	}
	return count, nil
}

func (e *Engine) cleanAccount(ctx context.Context, b *seedbox, group map[string]CleanupRow, apps []arr.Instance) (int, error) {
	release, err := e.hold(ctx, b)
	if err != nil {
		return 0, err
	}
	defer release()
	ts, err := e.listing(ctx, b, 0)
	if err != nil {
		return 0, errPreview
	}
	e.mu.Lock()
	set := e.Config.Get()
	dl := b.dl
	var ids []string
	if slices.Contains(e.boxes, b) && slices.Equal(apps, set.Arrs) && ctx.Err() == nil {
		for _, t := range ts {
			r, selected := group[t.ID]
			if !selected || !strings.EqualFold(t.Hash, r.hash) || t.Created != r.created || cmp.Or(t.Name, r.hash) != r.Name {
				continue
			}
			if row, ok := e.candidate(b, t, set); ok && row.Reason == "" {
				ids = append(ids, t.ID)
			}
		}
	}
	if len(ids) != len(group) {
		e.mu.Unlock()
		return 0, errPreview
	}
	for _, r := range group {
		if err := e.ignoreFetch(r.hash, accountKey(b.account, r.id)); err != nil {
			e.mu.Unlock()
			return 0, err
		}
	}
	for _, r := range group {
		e.deleting[r.hash] = true
	}
	e.mu.Unlock()

	gone, _ := removeIDs(ctx, dl, ids, group)
	e.mu.Lock()
	defer e.mu.Unlock()
	b.stale()
	for _, r := range group {
		delete(e.deleting, r.hash)
		if slices.Contains(gone, r.id) {
			e.forget(b, debrid.Torrent{ID: r.id, Hash: r.hash})
		}
	}
	slog.Info("ménage sur "+dl.Name(), "retraits confirmés", len(gone))
	if len(gone) != len(ids) {
		return len(gone), errors.New("retrait non confirmé, vérifie le compte")
	}
	return len(gone), nil
}
