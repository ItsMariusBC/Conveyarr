// Package store persists Conveyarr's state in a single bbolt file.
package store

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	bolt "go.etcd.io/bbolt"
)

var (
	bStreams = []byte("streams")
	bItems   = []byte("items")
	bFiles   = []byte("torrents")
	bMeta    = []byte("meta")
	bHistory = []byte("history")
	bStats   = []byte("stats")
	bLogs    = []byte("logs")
)

const historyMax = 500

// Store is a JSON key/value store.
type Store struct{ db *bolt.DB }

// Open opens or creates the database.
func Open(path string) (*Store, error) {
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: 5 * time.Second})
	if err != nil {
		return nil, err
	}
	err = db.Update(func(tx *bolt.Tx) error {
		for _, b := range [][]byte{bStreams, bItems, bFiles, bMeta, bHistory, bStats, bLogs} {
			if _, err := tx.CreateBucketIfNotExists(b); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

var errUnchanged = errors.New("valeur inchangée")

func (s *Store) put(bucket []byte, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	err = s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucket)
		if bytes.Equal(b.Get([]byte(key)), raw) {
			return errUnchanged // even an empty commit would write to disk
		}
		return b.Put([]byte(key), raw)
	})
	if err == errUnchanged {
		return nil
	}
	return err
}

// GetMeta reads a named document into v. It reports whether it exists.
func (s *Store) GetMeta(key string, v any) (bool, error) {
	var raw []byte
	err := s.db.View(func(tx *bolt.Tx) error {
		raw = append(raw, tx.Bucket(bMeta).Get([]byte(key))...)
		return nil
	})
	if err != nil || raw == nil {
		return false, err
	}
	return true, json.Unmarshal(raw, v)
}

// PutMeta writes a named document.
func (s *Store) PutMeta(key string, v any) error { return s.put(bMeta, key, v) }

// CreateItem commits the source and item together. An old orphaned .torrent
// must never take precedence over a fresh magnet.
func (s *Store) CreateItem(hash string, item any, torrent []byte) error {
	raw, err := json.Marshal(item)
	if err != nil {
		return err
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		key := []byte(hash)
		b := tx.Bucket(bItems)
		if b.Get(key) != nil {
			return errors.New("un transfert existe déjà pour cette empreinte dans la base")
		}
		if err := b.Put(key, raw); err != nil {
			return err
		}
		if len(torrent) == 0 {
			return tx.Bucket(bFiles).Delete(key)
		}
		return tx.Bucket(bFiles).Put(key, torrent)
	})
}

// PutItem saves an item.
func (s *Store) PutItem(hash string, v any) error { return s.put(bItems, hash, v) }

// EachItem calls fn with every saved item.
func (s *Store) EachItem(fn func(hash string, raw []byte) error) error {
	return s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bItems).ForEach(func(k, v []byte) error { return fn(string(k), v) })
	})
}

func deleteItem(tx *bolt.Tx, hash string) error {
	if err := tx.Bucket(bFiles).Delete([]byte(hash)); err != nil {
		return err
	}
	return tx.Bucket(bItems).Delete([]byte(hash))
}

// DeleteItem removes an item and its .torrent file.
func (s *Store) DeleteItem(hash string) error {
	return s.db.Update(func(tx *bolt.Tx) error { return deleteItem(tx, hash) })
}

// MigrateRemovals replaces the legacy queue in one transaction.
func (s *Store) MigrateRemovals(queue any) error {
	raw, err := json.Marshal(queue)
	if err != nil {
		return err
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bMeta)
		if err := b.Put([]byte("removalQueue"), raw); err != nil {
			return err
		}
		return b.Delete([]byte("removals"))
	})
}

// PutTorrent keeps a .torrent file, so that a retry can send it again.
func (s *Store) PutTorrent(hash string, data []byte) error {
	return s.db.Update(func(tx *bolt.Tx) error { return tx.Bucket(bFiles).Put([]byte(hash), data) })
}

// GetTorrent returns a kept .torrent file, or nil.
func (s *Store) GetTorrent(hash string) []byte {
	var out []byte
	err := s.db.View(func(tx *bolt.Tx) error {
		out = append(out, tx.Bucket(bFiles).Get([]byte(hash))...)
		return nil
	})
	if err != nil {
		slog.Error("lecture du torrent impossible", "err", err)
	}
	return out
}

// FinishRemoval commits the item, remote cleanup and history together.
func (s *Store) FinishRemoval(hash string, queue, record any) (uint64, error) {
	removals, err := json.Marshal(queue)
	if err != nil {
		return 0, err
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return 0, err
	}
	var seq uint64
	err = s.db.Update(func(tx *bolt.Tx) error {
		if err := deleteItem(tx, hash); err != nil {
			return err
		}
		if err := tx.Bucket(bMeta).Put([]byte("removalQueue"), removals); err != nil {
			return err
		}
		b := tx.Bucket(bHistory)
		seq, err = b.NextSequence()
		if err != nil {
			return err
		}
		if err := b.Put(binary.BigEndian.AppendUint64(nil, seq), raw); err != nil {
			return err
		}
		if seq > historyMax {
			return b.Delete(binary.BigEndian.AppendUint64(nil, seq-historyMax))
		}
		return nil
	})
	return seq, err
}

// UpdateHistory records a confirmed import unless the entry has expired.
func (s *Store) UpdateHistory(seq uint64, record any) error {
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bHistory)
		key := binary.BigEndian.AppendUint64(nil, seq)
		if b.Get(key) == nil {
			return nil
		}
		return b.Put(key, raw)
	})
}

// History returns the records, newest first.
func (s *Store) History() []json.RawMessage {
	out := []json.RawMessage{}
	s.EachHistory(func(_ uint64, raw []byte) {
		out = append(out, append([]byte(nil), raw...))
	})
	return out
}

// EachHistory visits the records with their stable IDs, newest first.
func (s *Store) EachHistory(visit func(uint64, []byte)) {
	err := s.db.View(func(tx *bolt.Tx) error {
		c := tx.Bucket(bHistory).Cursor()
		for k, v := c.Last(); k != nil; k, v = c.Prev() {
			visit(binary.BigEndian.Uint64(k), v)
		}
		return nil
	})
	if err != nil {
		slog.Error("lecture de l’historique impossible", "err", err)
	}
}

// AddLogs saves lines in a row, the first one under this number, and forgets
// all but the last ones.
func (s *Store) AddLogs(first uint64, lines []json.RawMessage, keep uint64) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bLogs)
		next := first
		for _, raw := range lines {
			if err := b.Put(binary.BigEndian.AppendUint64(nil, next), raw); err != nil {
				return err
			}
			next++
		}
		c := b.Cursor()
		for k, _ := c.First(); k != nil && binary.BigEndian.Uint64(k)+keep < next; k, _ = c.First() {
			if err := c.Delete(); err != nil {
				return err
			}
		}
		return nil
	})
}

// EachLog calls fn with the saved lines, oldest first.
func (s *Store) EachLog(fn func(raw []byte) error) error {
	return s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bLogs).ForEach(func(_, v []byte) error { return fn(v) })
	})
}

// PutHour saves the statistics of an hour, counted since 1970.
func (s *Store) PutHour(hour int64, v any) error {
	return s.put(bStats, string(binary.BigEndian.AppendUint64(nil, uint64(hour))), v)
}

// EachHour calls fn with the saved statistics, from an hour to the last one.
func (s *Store) EachHour(from int64, fn func(hour int64, raw []byte) error) error {
	return s.db.View(func(tx *bolt.Tx) error {
		c := tx.Bucket(bStats).Cursor()
		for k, v := c.Seek(binary.BigEndian.AppendUint64(nil, uint64(from))); k != nil; k, v = c.Next() {
			if err := fn(int64(binary.BigEndian.Uint64(k)), v); err != nil {
				return err
			}
		}
		return nil
	})
}
