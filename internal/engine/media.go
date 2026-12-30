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

// What comes with a media file, and is no use without it.
var extraExt = map[string]bool{
	".srt": true, ".ass": true, ".ssa": true, ".sub": true, ".idx": true, ".sup": true, ".vtt": true, ".smi": true,
	".jpg": true, ".jpeg": true, ".png": true, ".nfo": true, ".txt": true, ".sfv": true,
	".cue": true, ".log": true, ".m3u": true, ".m3u8": true,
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

// nothingLeft reports whether the filters exclude every file, or every media
// file and leave only its extras. The user may still choose these alone.
func (it *Item) nothingLeft(set Settings) bool {
	app, _ := set.InstanceFor(it.Category)
	extras, media := false, false
	for _, f := range it.Files {
		ext := strings.ToLower(path.Ext(f.Path))
		switch useful := mediaFile(app.Kind, ext); {
		case f.Skip:
			media = media || useful
		case useful || !extraExt[ext] || it.Wanted != nil:
			return false
		default:
			extras = true
		}
	}
	return media || !extras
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
		it.setFailed(FailExcluded, "Tes réglages excluent tous les fichiers utiles de ce transfert"+list+". Vérifie les extensions et la taille minimale, puis réessaie.")
		return
	}
	it.setFailed(FailNoFiles, "Ce transfert ne contient que des fichiers exclus"+list+".")
}
