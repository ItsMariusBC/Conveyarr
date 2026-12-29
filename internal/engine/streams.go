package engine

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

// A title outlives both the transfer and the names given by the importer.
// File order is permanent: the signed addresses use these indexes.
type stream struct {
	ID         string
	Folder     string
	Name       string
	Category   string
	AppID      string
	Hash       string
	Magnet     string
	Account    string
	Provider   string
	RemoteID   string
	Created    time.Time
	Files      []streamFile
	State      string
	Attempt    time.Time
	AutoSelect bool
	checked    time.Time
}

type streamFile struct {
	Strm string
	Path string
	Size int64
	link *directLink
}

func (e *Engine) openStreams() error {
	e.streams = map[string]*stream{}
	e.mounting = map[string]*stream{}
	if ok, err := e.db.GetMeta("streamSecret", &e.streamSecret); err != nil {
		return err
	} else if !ok {
		e.streamSecret = RandomToken(32)
		if err := e.db.PutMeta("streamSecret", e.streamSecret); err != nil {
			return err
		}
	}
	return e.db.EachStream(func(data []byte) error {
		var s stream
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		if !validStreamID(s.ID) {
			return errors.New("identifiant de streaming invalide")
		}
		e.streams[s.ID] = &s
		return nil
	})
}

func (e *Engine) saveStream(s *stream) error {
	if err := e.db.PutStream(s.ID, s.Hash, s); err != nil {
		return err
	}
	e.streams[s.ID] = s
	return nil
}

func (e *Engine) StopStream(id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if s := e.streams[id]; s != nil {
		if it := e.items[s.Hash]; it != nil && it.KeepID == id {
			return errors.New("un téléchargement est en cours pour ce titre")
		}
	}
	return e.stopStream(id)
}

func (e *Engine) stopStream(id string) error {
	s := e.streams[id]
	if s == nil {
		return ErrNotFound
	}
	if err := e.db.DeleteStream(id); err != nil {
		return err
	}
	delete(e.streams, id)
	if it := e.items[s.Hash]; it != nil && it.StreamID == id && it.Imported {
		e.releaseRemote(it, e.Config.Get())
		e.save(it)
	}
	kick(e.kickRemote)
	return nil
}

func (e *Engine) streaming(account, id, hash string) bool {
	for _, s := range e.streams {
		if s.Account == account && (id != "" && s.RemoteID == id || hash != "" && strings.EqualFold(s.Hash, hash)) {
			return true
		}
	}
	return false
}

type StreamView struct {
	Keeping   string `json:"keeping,omitempty"`
	KeepError string `json:"keepError,omitempty"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	Category  string `json:"category"`
	Provider  string `json:"provider"`
	Size      int64  `json:"size"`
	Files     int    `json:"files"`
	Created   int64  `json:"created"`
	State     string `json:"state"`
}

func (e *Engine) Streams() []StreamView {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]StreamView, 0, len(e.streams))
	for _, s := range e.streams {
		v := StreamView{ID: s.ID, Name: s.Name, Category: s.Category, Provider: s.Provider, Files: len(s.Files), Created: s.Created.Unix(), State: cmp.Or(s.State, "ready")}
		for _, f := range s.Files {
			v.Size += f.Size
		}
		if e.seedbox(s.Account) == nil {
			v.State = "unavailable"
		}
		if it := e.items[s.Hash]; it != nil && it.KeepID == s.ID {
			v.Keeping = "downloading"
			if it.Phase == Done {
				v.Keeping = "importing"
				v.KeepError = it.arrError
			}
			if it.Phase == Failed {
				v.Keeping = "failed"
				v.KeepError = it.Error
			}
		}
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b StreamView) int { return cmp.Or(cmp.Compare(b.Created, a.Created), cmp.Compare(a.ID, b.ID)) })
	return out
}

func (e *Engine) updateStream(s *stream, id, state string) {
	if s.RemoteID == id && s.State == state {
		return
	}
	if s.RemoteID != id || state != "" {
		for i := range s.Files {
			s.Files[i].link = nil
		}
	}
	if state == "unavailable" && s.State != state {
		e.tell(AlertExpiry, "Streaming indisponible sur "+e.service(&Item{Account: s.Account}), s.Name)
	}
	if s.RemoteID != id {
		if it := e.items[s.Hash]; it != nil && it.Account == s.Account && it.RemoteID == s.RemoteID {
			it.RemoteID = id
			e.save(it)
		}
		for i, r := range e.removals {
			if r.Account == s.Account && r.ID == s.RemoteID && r.Hash == s.Hash {
				e.removals[i].ID = id
				e.saveRemovals()
			}
		}
	}
	if state != "repairing" {
		s.AutoSelect = false
	}
	s.RemoteID, s.State = id, state
	if err := e.saveStream(s); err != nil {
		slog.Error("état du streaming non enregistré", "err", err)
	}
}

// Reuse the complete account inventory. A failed or stale list is never
// evidence of a disappearance. Record the attempt before sending anything.
func (e *Engine) checkStreams(b *seedbox) {
	e.mu.Lock()
	defer e.mu.Unlock()
	seen := &b.seen
	if b.mutating || seen.err != nil || seen.at.IsZero() || !slices.Contains(e.boxes, b) {
		return
	}
	for _, s := range e.streams {
		if s.Account != b.account || !seen.at.After(s.Created) || s.checked == seen.at {
			continue
		}
		s.checked = seen.at
		n := slices.IndexFunc(seen.torrents, func(t debrid.Torrent) bool {
			return strings.EqualFold(t.Hash, s.Hash) || t.Hash == "" && t.ID == s.RemoteID
		})
		if n >= 0 {
			t := seen.torrents[n]
			state := ""
			// A magnet can finish conversion after Add. Only select files
			// on our own new torrent, and only once, even across a restart.
			if t.Waiting && s.AutoSelect && t.ID == s.RemoteID {
				s.AutoSelect = false
				if err := e.saveStream(s); err != nil {
					return
				}
				dl := b.dl
				b.mutating = true
				e.mu.Unlock()
				ctx, cancel := context.WithTimeout(e.ctx, 30*time.Second)
				err := dl.Choose(ctx, t.ID, nil)
				cancel()
				e.mu.Lock()
				b.mutating = false
				b.stale()
				if err != nil && debrid.Code(err) != "alreadyDone" && e.streams[s.ID] == s {
					e.updateStream(s, t.ID, "unavailable")
				}
				return
			}
			if t.Failed || t.Waiting {
				state = "unavailable"
			} else if t.Percent < 100 || t.SrvMaint {
				state = "repairing"
			}
			e.updateStream(s, t.ID, state)
			continue
		}
		if s.State == "unavailable" {
			continue
		}
		if time.Since(s.Attempt) < 24*time.Hour {
			e.updateStream(s, s.RemoteID, "unavailable")
			continue
		}
		req := debrid.Request{Hash: s.Hash, Name: s.Name, Magnet: s.Magnet, File: e.db.GetTorrent("stream:" + s.ID), CachedOnly: e.Config.Get().cachedOnly(s.Category), Present: map[string]string{}}
		if req.Magnet == "" && len(req.File) == 0 {
			e.updateStream(s, s.RemoteID, "unavailable")
			continue
		}
		for _, row := range seen.torrents {
			req.Present[row.ID] = row.Hash
		}
		s.Attempt, s.State = time.Now(), "repairing"
		if err := e.saveStream(s); err != nil {
			return
		}
		dl := b.dl
		b.mutating = true
		e.mu.Unlock()
		ctx, cancel := context.WithTimeout(e.ctx, 45*time.Second)
		t, err := dl.Add(ctx, req)
		cancel()
		e.mu.Lock()
		b.mutating = false
		b.stale()
		if e.streams[s.ID] != s {
			return
		}
		if err != nil || t.ID == "" || t.Failed || t.Hash != "" && !strings.EqualFold(t.Hash, s.Hash) {
			e.updateStream(s, s.RemoteID, "unavailable")
			return
		}
		s.AutoSelect = dl.ID() == "realdebrid" && !t.Existing && t.Status == debrid.StatusVerifying
		state := "repairing"
		if t.Percent >= 100 {
			state = ""
		}
		e.updateStream(s, t.ID, state)
		return
	}
}

func (e *Engine) StreamCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.streams)
}
