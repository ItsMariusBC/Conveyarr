package store

import (
	"encoding/json"

	bolt "go.etcd.io/bbolt"
)

// Store the source separately so updating a title never rewrites a large torrent.
func (s *Store) PutStream(id, hash string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		streams := tx.Bucket(bStreams)
		if streams.Get([]byte(id)) == nil {
			files := tx.Bucket(bFiles)
			if raw := files.Get([]byte(hash)); raw != nil {
				if err := files.Put([]byte("stream:"+id), raw); err != nil {
					return err
				}
			}
		}
		return streams.Put([]byte(id), data)
	})
}

func (s *Store) EachStream(visit func([]byte) error) error {
	return s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bStreams).ForEach(func(_, data []byte) error { return visit(data) })
	})
}

func (s *Store) DeleteStream(id string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		if err := tx.Bucket(bFiles).Delete([]byte("stream:" + id)); err != nil {
			return err
		}
		return tx.Bucket(bStreams).Delete([]byte(id))
	})
}
