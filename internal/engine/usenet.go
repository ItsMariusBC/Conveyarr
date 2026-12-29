package engine

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ItsMariusBC/Conveyarr/internal/torrent"
)

const Usenet = "usenet"

func (s Settings) UsenetEnabled() bool {
	return s.Usenet && s.Debrid("torbox").Key != "" && slices.Contains(s.Providers(), "torbox")
}

// Never use a subject or an indexer's URL as the release name.
func nzbMeta(file []byte, name string) (torrent.Meta, error) {
	type article struct {
		Segment string `xml:"segments>segment"`
	}
	var doc struct {
		XMLName xml.Name  `xml:"nzb"`
		Files   []article `xml:"file"`
	}
	if xml.Unmarshal(file, &doc) != nil || !slices.ContainsFunc(doc.Files, func(f article) bool { return strings.TrimSpace(f.Segment) != "" }) {
		return torrent.Meta{}, errors.New("fichier NZB illisible ou sans article")
	}
	sum := sha1.Sum(file)
	name = filepath.Base(name)
	if strings.EqualFold(filepath.Ext(name), ".nzb") {
		name = strings.TrimSuffix(name, filepath.Ext(name))
	}
	return torrent.Meta{Hash: hex.EncodeToString(sum[:]), Name: CleanName(name)}, nil
}
