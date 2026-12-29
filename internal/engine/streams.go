package engine

import (
	"encoding/json"
	"time"
)

// A title outlives both the transfer and the names given by the importer.
// File order is permanent: the signed addresses use these indexes.
type stream struct {
	ID       string
	Name     string
	Category string
	AppID    string
	Hash     string
	Magnet   string
	Account  string
	Provider string
	RemoteID string
	Created  time.Time
	Files    []streamFile
}

type streamFile struct {
	Path string
	Size int64
	link *directLink
}

func (e *Engine) openStreams() error {
	e.streams = map[string]*stream{}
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
	if e.streams[id] == nil {
		return ErrNotFound
	}
	if err := e.db.DeleteStream(id); err != nil {
		return err
	}
	delete(e.streams, id)
	kick(e.kickRemote)
	return nil
}
