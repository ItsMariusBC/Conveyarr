package engine

import (
	"path"
	"slices"
	"strings"

	"github.com/ItsMariusBC/Conveyarr/internal/arr"
)

var audioExt = map[string]bool{
	".mp2": true, ".mp3": true, ".m4a": true, ".m4b": true, ".m4p": true, ".mp4a": true,
	".aac": true, ".ogg": true, ".oga": true, ".opus": true, ".vorbis": true, ".wma": true,
	".wav": true, ".wv": true, ".wavpack": true, ".flac": true, ".alac": true, ".ape": true,
	".aif": true, ".aiff": true, ".aifc": true,
}

var bookExt = map[string]bool{
	".epub": true, ".kepub": true, ".mobi": true, ".azw": true, ".azw3": true, ".pdf": true,
	".fb2": true, ".cbz": true, ".cbr": true, ".txt": true, ".html": true, ".htm": true,
}

func mediaFile(kind, ext string) bool {
	switch kind {
	case arr.Lidarr:
		return audioExt[ext]
	case arr.Readarr:
		return bookExt[ext] || audioExt[ext]
	default:
		return videoExt[ext] != ""
	}
}

// Keep text editions for Readarr without changing the saved list or overriding
// a custom filter.
func (s Settings) ignoredExtensions(category string) []string {
	app, _ := s.InstanceFor(category)
	if app.Kind == arr.Readarr && slices.Equal(s.IgnoreExt, defaults().IgnoreExt) {
		return slices.DeleteFunc(slices.Clone(s.IgnoreExt), func(ext string) bool { return bookExt["."+ext] })
	}
	return s.IgnoreExt
}

// A filter that excludes valid media must not put the release on a blocklist.
func (it *Item) excluded(set Settings) {
	app, _ := set.InstanceFor(it.Category)
	var excluded []string
	useful := false
	for _, f := range it.Files {
		ext := strings.ToLower(path.Ext(f.Path))
		useful = useful || mediaFile(app.Kind, ext)
		if ext != "" && set.excludes(ext) && !slices.Contains(excluded, ext) {
			excluded = append(excluded, ext)
		}
	}
	list := ""
	if len(excluded) != 0 {
		list = " (" + strings.Join(excluded, ", ") + ")"
	}
	if useful || len(set.AllowExt) != 0 {
		it.setFailed(FailExcluded, "Tes réglages excluent tous les fichiers de ce transfert"+list+". Vérifie les extensions et la taille minimale, puis réessaie.")
		return
	}
	it.setFailed(FailNoFiles, "Ce transfert ne contient que des fichiers exclus"+list+".")
}
