// Package store persists Conveyarr's state in a single bbolt file.
package store

import (
	"encoding/binary"
	"encoding/json"
	"time"

	bolt "go.etcd.io/bbolt"
)

var (
	bItems   = []byte("items")
	bFiles   = []byte("torrents")
	bMeta    = []byte("meta")
	bHistory = []byte("history")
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
		for _, b := range [][]byte{bItems, bFiles, bMeta, bHistory} {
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

func (s *Store) put(bucket []byte, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.db.Update(func(tx *bolt.Tx) error { return tx.Bucket(bucket).Put([]byte(key), raw) })
}

// GetMeta reads a named document into v. It reports whether it exists.
func (s *Store) GetMeta(key string, v any) (bool, error) {
	var raw []byte
	_ = s.db.View(func(tx *bolt.Tx) error {
		raw = append(raw, tx.Bucket(bMeta).Get([]byte(key))...)
		return nil
	})
	if raw == nil {
		return false, nil
	}
	return true, json.Unmarshal(raw, v)
}

// PutMeta writes a named document.
func (s *Store) PutMeta(key string, v any) error { return s.put(bMeta, key, v) }

// PutItem saves an item.
func (s *Store) PutItem(hash string, v any) error { return s.put(bItems, hash, v) }

// EachItem calls fn with every saved item.
func (s *Store) EachItem(fn func(hash string, raw []byte) error) error {
	return s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bItems).ForEach(func(k, v []byte) error { return fn(string(k), v) })
	})
}

// DeleteItem removes an item and its .torrent file.
func (s *Store) DeleteItem(hash string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		if err := tx.Bucket(bFiles).Delete([]byte(hash)); err != nil {
			return err
		}
		return tx.Bucket(bItems).Delete([]byte(hash))
	})
}

// PutTorrent keeps a .torrent file, so that a retry can send it again.
func (s *Store) PutTorrent(hash string, data []byte) error {
	return s.db.Update(func(tx *bolt.Tx) error { return tx.Bucket(bFiles).Put([]byte(hash), data) })
}

// GetTorrent returns a kept .torrent file, or nil.
func (s *Store) GetTorrent(hash string) []byte {
	var out []byte
	_ = s.db.View(func(tx *bolt.Tx) error {
		out = append(out, tx.Bucket(bFiles).Get([]byte(hash))...)
		return nil
	})
	return out
}

// AddHistory appends a record and drops the oldest ones past the limit.
func (s *Store) AddHistory(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bHistory)
		seq, err := b.NextSequence()
		if err != nil {
			return err
		}
		key := binary.BigEndian.AppendUint64(nil, seq)
		if err := b.Put(key, raw); err != nil {
			return err
		}
		if seq > historyMax {
			limit := binary.BigEndian.AppendUint64(nil, seq-historyMax)
			var old [][]byte
			c := b.Cursor()
			for k, _ := c.First(); k != nil && string(k) <= string(limit); k, _ = c.Next() {
				old = append(old, append([]byte(nil), k...))
			}
			for _, k := range old {
				if err := b.Delete(k); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// History returns the records, newest first.
func (s *Store) History() []json.RawMessage {
	out := []json.RawMessage{}
	_ = s.db.View(func(tx *bolt.Tx) error {
		c := tx.Bucket(bHistory).Cursor()
		for k, v := c.Last(); k != nil; k, v = c.Prev() {
			out = append(out, append([]byte(nil), v...))
		}
		return nil
	})
	return out
}
