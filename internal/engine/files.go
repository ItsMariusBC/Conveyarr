package engine

import (
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ItsMariusBC/Conveyarr/internal/debridlink"
)

var videoExt = map[string]bool{
	".mkv": true, ".mp4": true, ".avi": true, ".m4v": true, ".ts": true, ".m2ts": true, ".wmv": true,
	".mov": true, ".mpg": true, ".mpeg": true, ".webm": true, ".iso": true, ".vob": true, ".flv": true,
}

var sampleRe = regexp.MustCompile(`(?i)(^|[^a-z0-9])sample([^a-z0-9]|$)`)

const sampleMax = 300 << 20

// CleanName makes one path component safe on Linux, Windows and SMB shares.
func CleanName(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 || r == utf8.RuneError || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, s)
	s = strings.TrimRight(strings.TrimSpace(s), ". ")
	if len(s) > 230 {
		ext := path.Ext(s)
		if len(ext) > 10 {
			ext = ""
		}
		cut := 230 - len(ext)
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut] + ext
	}
	if s == "" {
		return "_"
	}
	return s
}

// folderName is the name of the folder that receives a torrent. A single-file
// torrent is named after its file, whose extension must not end up on a folder.
func folderName(name string) string {
	if ext := path.Ext(name); videoExt[strings.ToLower(ext)] {
		name = strings.TrimSuffix(name, ext)
	}
	return CleanName(name)
}

// planFiles turns the remote file list into local relative paths and decides
// which files are worth downloading.
func planFiles(remote []debridlink.File, ignoreExt []string, skipSamples bool) []*File {
	parts := make([][]string, len(remote))
	sharedRoot := len(remote) > 0
	for i, f := range remote {
		for _, p := range strings.Split(f.Path, "/") {
			if p != "" {
				parts[i] = append(parts[i], CleanName(p))
			}
		}
		if len(parts[i]) == 0 {
			parts[i] = []string{CleanName(f.ID)}
		}
		if len(parts[i]) < 2 || parts[i][0] != parts[0][0] {
			sharedRoot = false
		}
	}

	realVideo := false
	isSample := make([]bool, len(remote))
	out := make([]*File, len(remote))
	used := map[string]bool{}
	for i, f := range remote {
		p := parts[i]
		if sharedRoot {
			p = p[1:] // the torrent's own folder replaces it
		}
		rel := path.Join(p...)
		for used[strings.ToLower(rel)] {
			ext := path.Ext(rel)
			rel = strings.TrimSuffix(rel, ext) + "_" + ext
		}
		used[strings.ToLower(rel)] = true

		ext := strings.ToLower(path.Ext(rel))
		if videoExt[ext] {
			isSample[i] = f.Size < sampleMax && sampleRe.MatchString(rel)
			realVideo = realVideo || !isSample[i]
		}
		out[i] = &File{
			ID: f.ID, Path: rel, Size: f.Size, Percent: f.Percent, url: f.URL,
			Skip: slices.Contains(ignoreExt, strings.TrimPrefix(ext, ".")),
		}
	}
	if skipSamples && realVideo {
		for i := range out {
			out[i].Skip = out[i].Skip || isSample[i]
		}
	}
	return out
}

// moveDir renames a folder, and copies it when the destination is on another
// file system.
func moveDir(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o777); err != nil {
		return err
	}
	if os.Rename(src, dst) == nil {
		return nil
	}
	tmp := dst + ".partial"
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	err := filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		to := filepath.Join(tmp, rel)
		if d.IsDir() {
			return os.MkdirAll(to, 0o777)
		}
		return copyFile(p, to)
	})
	if err == nil {
		err = os.Rename(tmp, dst)
	}
	if err != nil {
		os.RemoveAll(tmp)
		return err
	}
	return os.RemoveAll(src)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
