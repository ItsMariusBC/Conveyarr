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
	"math"
	"net/url"
	"strconv"
	"strings"
)

// Meta describes a torrent. Hash is lowercase hex: the v1 hash when there is
// one, otherwise the v2 hash. The *arr apps use the same rule, and they track
// downloads by that hash.
type Meta struct {
	Hash    string
	HashV2  string // also present on hybrids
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
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return Meta{}, errors.New("paramètres du magnet invalides")
	}
	var v1, v2 string
	for key, values := range q {
		if key != "xt" && !strings.HasPrefix(key, "xt.") {
			continue
		}
		for _, xt := range values {
			low := strings.ToLower(xt)
			switch {
			case strings.HasPrefix(low, "urn:btih:"):
				h, err := NormalizeHash(xt[len("urn:btih:"):])
				if err != nil || len(h) != 40 || v1 != "" && v1 != h {
					return Meta{}, errors.New("empreinte v1 invalide ou contradictoire")
				}
				v1 = h
			case strings.HasPrefix(low, "urn:btmh:"):
				h, ok := strings.CutPrefix(low, "urn:btmh:1220")
				if !ok || len(h) != 64 || !isHex(h) || v2 != "" && v2 != h {
					return Meta{}, errors.New("empreinte v2 invalide ou contradictoire")
				}
				v2 = h
			}
		}
	}
	m := Meta{Hash: v1, HashV2: v2, Name: strings.TrimSpace(q.Get("dn"))}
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
		if err == nil && len(b) == sha1.Size {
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
	var m Meta
	err := d.dict(func(key string) error {
		if key != "info" {
			return d.skip(0)
		}
		var err error
		m, err = d.info()
		return err
	})
	if err != nil {
		return Meta{}, fmt.Errorf("fichier .torrent invalide : %w", err)
	}
	if d.i != len(data) {
		return Meta{}, errors.New("données après la fin du fichier .torrent")
	}
	if m.Hash == "" {
		return Meta{}, errors.New("fichier .torrent sans section info")
	}
	return m, nil
}

func (d *decoder) info() (Meta, error) {
	start := d.i
	var m Meta
	var single, multi, tree, v2 bool
	var v1Size, v2Size fileSizes
	var pieceLength int64
	pieces := -1
	err := d.dict(func(key string) error {
		var err error
		switch key {
		case "name":
			m.Name, err = d.str()
		case "private":
			n, err := d.int()
			m.Private = n == 1
			return err
		case "length":
			single = true
			v1Size.total, err = d.int()
		case "files":
			multi = true
			return d.list(func() error { return d.file(&v1Size, false) })
		case "piece length":
			pieceLength, err = d.int()
		case "pieces":
			s, err := d.str()
			pieces = len(s)
			return err
		case "meta version":
			version, err := d.int()
			if err != nil || version != 2 {
				return errors.New("version du torrent inconnue")
			}
			v2 = true
		case "file tree":
			tree = true
			return d.tree(&v2Size, 0)
		default:
			return d.skip(0)
		}
		return err
	})
	if err != nil {
		return Meta{}, err
	}
	info := d.b[start:d.i]
	if m.Name == "" || pieceLength <= 0 || tree != v2 || !v2 && pieces < 0 {
		return Meta{}, errors.New("informations du torrent incomplètes")
	}
	if pieces >= 0 || single || multi {
		if single == multi || v1Size.total <= 0 || pieces < 0 || pieces%20 != 0 || int64(pieces/20) != 1+(v1Size.total-1)/pieceLength {
			return Meta{}, errors.New("tailles ou pièces du torrent v1 incohérentes")
		}
		sum := sha1.Sum(info)
		m.Hash = hex.EncodeToString(sum[:])
		m.Size = v1Size.total - v1Size.padding
	}
	if v2 {
		if pieceLength < 16384 || pieceLength&(pieceLength-1) != 0 || v2Size.total == 0 || m.Hash != "" && m.Size != v2Size.total {
			return Meta{}, errors.New("tailles ou pièces du torrent v2 incohérentes")
		}
		sum := sha256.Sum256(info)
		m.HashV2 = hex.EncodeToString(sum[:])
		if m.Hash == "" {
			m.Hash = m.HashV2
		}
		m.Size = v2Size.total
	}
	return m, nil
}

type fileSizes struct {
	total, padding int64
}

func (d *decoder) file(s *fileSizes, v2 bool) error {
	length := int64(-1)
	var path, padding, root bool
	// Some v1 torrents store path before length. Hash the original order.
	err := d.dictionary(v2, func(key string) error {
		switch key {
		case "length":
			n, err := d.int()
			length = n
			return err
		case "path":
			return d.list(func() error {
				name, err := d.str()
				if err != nil || name == "" {
					return errBencode
				}
				path = true
				return nil
			})
		case "attr":
			attr, err := d.str()
			padding = strings.Contains(attr, "p")
			return err
		case "pieces root":
			hash, err := d.str()
			root = len(hash) == sha256.Size
			return err
		}
		return d.skip(0)
	})
	if err != nil || length < 0 || length > math.MaxInt64-s.total || !v2 && !path || v2 && length > 0 && !root {
		return errBencode
	}
	s.total += length
	if padding {
		s.padding += length
	}
	return nil
}

func (d *decoder) tree(s *fileSizes, depth int) error {
	if depth > maxDepth {
		return errBencode
	}
	leaf := false
	return d.dict(func(key string) error {
		if leaf || depth == 0 && key == "" {
			return errBencode
		}
		if key == "" {
			leaf = true
			return d.file(s, true)
		}
		return d.tree(s, depth+1)
	})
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
	if d.i == start || d.i >= len(d.b) || d.b[d.i] != ':' || d.i-start > 1 && d.b[start] == '0' {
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
	raw := string(d.b[start:d.i])
	n, err := strconv.ParseInt(raw, 10, 64)
	d.i++
	if err != nil || strconv.FormatInt(n, 10) != raw {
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
	return d.dictionary(true, value)
}

func (d *decoder) dictionary(ordered bool, value func(key string) error) error {
	if c, err := d.peek(); err != nil || c != 'd' {
		return errBencode
	}
	d.i++
	var previous string
	seen := map[string]bool{}
	first := true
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
		if err != nil || ordered && !first && key <= previous || !ordered && seen[key] {
			return errBencode
		}
		if !ordered {
			seen[key] = true
		}
		previous, first = key, false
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
