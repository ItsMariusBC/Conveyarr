// Package torrent extracts what Conveyarr needs from magnets and .torrent
// files: the info hash (computed exactly like Radarr/Sonarr do), the name and
// the private flag.
package torrent

import (
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// Meta describes a torrent. Hash is lowercase hex: the v1 hash when there is
// one, otherwise the v2 hash. The *arr apps use the same rule, and they track
// downloads by that hash.
type Meta struct {
	Hash    string
	Name    string
	Size    int64
	Private bool
}

// ParseMagnet reads a magnet link.
func ParseMagnet(raw string) (Meta, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Scheme, "magnet") {
		return Meta{}, errors.New("lien magnet invalide")
	}
	q := u.Query()
	var v1, v2 string
	for key, values := range q {
		if key != "xt" && !strings.HasPrefix(key, "xt.") {
			continue
		}
		for _, xt := range values {
			low := strings.ToLower(xt)
			switch {
			case strings.HasPrefix(low, "urn:btih:"):
				if h, err := NormalizeHash(xt[len("urn:btih:"):]); err == nil {
					v1 = h
				}
			case strings.HasPrefix(low, "urn:btmh:1220"):
				h := low[len("urn:btmh:1220"):]
				if len(h) == 64 && isHex(h) {
					v2 = h
				}
			}
		}
	}
	m := Meta{Hash: v1, Name: strings.TrimSpace(q.Get("dn"))}
	if m.Hash == "" {
		m.Hash = v2
	}
	if m.Hash == "" {
		return Meta{}, errors.New("magnet sans empreinte BitTorrent")
	}
	if n, err := strconv.ParseInt(q.Get("xl"), 10, 64); err == nil && n > 0 {
		m.Size = n
	}
	return m, nil
}

// NormalizeHash accepts a hex (v1 or v2) or base32 (v1) info hash.
func NormalizeHash(h string) (string, error) {
	h = strings.TrimSpace(h)
	switch len(h) {
	case 40, 64:
		h = strings.ToLower(h)
		if isHex(h) {
			return h, nil
		}
	case 32:
		b, err := base32.StdEncoding.DecodeString(strings.ToUpper(h))
		if err == nil {
			return hex.EncodeToString(b), nil
		}
	}
	return "", errors.New("empreinte invalide")
}

func isHex(s string) bool {
	_, err := hex.DecodeString(s)
	return err == nil
}

// ParseFile reads a .torrent file.
func ParseFile(data []byte) (Meta, error) {
	d := decoder{b: data}
	if len(data) == 0 || data[0] != 'd' {
		return Meta{}, errors.New("ce n'est pas un fichier .torrent")
	}
	var info []byte
	err := d.dict(func(key string) error {
		start := d.i
		if err := d.skip(0); err != nil {
			return err
		}
		if key == "info" {
			info = data[start:d.i]
		}
		return nil
	})
	if err != nil {
		return Meta{}, fmt.Errorf("fichier .torrent invalide : %w", err)
	}
	if len(info) == 0 || info[0] != 'd' {
		return Meta{}, errors.New("fichier .torrent sans section info")
	}

	var m Meta
	var hasPieces bool
	d = decoder{b: info}
	err = d.dict(func(key string) error {
		switch key {
		case "name":
			s, err := d.str()
			m.Name = s
			return err
		case "private":
			n, err := d.int()
			m.Private = n == 1
			return err
		case "length":
			n, err := d.int()
			m.Size += n
			return err
		case "pieces":
			hasPieces = true
		case "files":
			return d.list(func() error {
				return d.dict(func(k string) error {
					if k == "length" {
						n, err := d.int()
						m.Size += n
						return err
					}
					return d.skip(0)
				})
			})
		}
		return d.skip(0)
	})
	if err != nil {
		return Meta{}, fmt.Errorf("fichier .torrent invalide : %w", err)
	}
	if hasPieces {
		sum := sha1.Sum(info)
		m.Hash = hex.EncodeToString(sum[:])
	} else {
		sum := sha256.Sum256(info)
		m.Hash = hex.EncodeToString(sum[:])
	}
	return m, nil
}

// decoder is a minimal bencode reader that can skip values and report offsets,
// which is what hashing the raw info dictionary requires.
type decoder struct {
	b []byte
	i int
}

var errBencode = errors.New("bencode malformé")

const maxDepth = 64

func (d *decoder) peek() (byte, error) {
	if d.i >= len(d.b) {
		return 0, errBencode
	}
	return d.b[d.i], nil
}

func (d *decoder) str() (string, error) {
	start := d.i
	for d.i < len(d.b) && d.b[d.i] >= '0' && d.b[d.i] <= '9' {
		d.i++
	}
	if d.i == start || d.i >= len(d.b) || d.b[d.i] != ':' {
		return "", errBencode
	}
	n, err := strconv.Atoi(string(d.b[start:d.i]))
	d.i++
	if err != nil || n < 0 || n > len(d.b)-d.i {
		return "", errBencode
	}
	s := string(d.b[d.i : d.i+n])
	d.i += n
	return s, nil
}

func (d *decoder) int() (int64, error) {
	if c, err := d.peek(); err != nil || c != 'i' {
		return 0, errBencode
	}
	d.i++
	start := d.i
	for d.i < len(d.b) && d.b[d.i] != 'e' {
		d.i++
	}
	if d.i >= len(d.b) {
		return 0, errBencode
	}
	n, err := strconv.ParseInt(string(d.b[start:d.i]), 10, 64)
	d.i++
	if err != nil {
		return 0, errBencode
	}
	return n, nil
}

func (d *decoder) list(item func() error) error {
	if c, err := d.peek(); err != nil || c != 'l' {
		return errBencode
	}
	d.i++
	for {
		c, err := d.peek()
		if err != nil {
			return err
		}
		if c == 'e' {
			d.i++
			return nil
		}
		if err := item(); err != nil {
			return err
		}
	}
}

func (d *decoder) dict(value func(key string) error) error {
	if c, err := d.peek(); err != nil || c != 'd' {
		return errBencode
	}
	d.i++
	for {
		c, err := d.peek()
		if err != nil {
			return err
		}
		if c == 'e' {
			d.i++
			return nil
		}
		key, err := d.str()
		if err != nil {
			return err
		}
		if err := value(key); err != nil {
			return err
		}
	}
}

func (d *decoder) skip(depth int) error {
	if depth > maxDepth {
		return errBencode
	}
	c, err := d.peek()
	if err != nil {
		return err
	}
	switch {
	case c == 'i':
		_, err := d.int()
		return err
	case c == 'l':
		return d.list(func() error { return d.skip(depth + 1) })
	case c == 'd':
		return d.dict(func(string) error { return d.skip(depth + 1) })
	default:
		_, err := d.str()
		return err
	}
}
