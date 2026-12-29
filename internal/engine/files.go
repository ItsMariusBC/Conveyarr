package engine

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

// Minimal container images have no system MIME database.
var videoExt = map[string]string{
	".mkv": "video/x-matroska", ".mp4": "video/mp4", ".avi": "video/x-msvideo", ".m4v": "video/mp4",
	".ts": "video/mp2t", ".m2ts": "video/mp2t", ".wmv": "video/x-ms-wmv", ".mov": "video/quicktime",
	".mpg": "video/mpeg", ".mpeg": "video/mpeg", ".webm": "video/webm", ".iso": "application/x-iso9660-image",
	".vob": "video/mpeg", ".flv": "video/x-flv",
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
	if s == "" {
		return "_"
	}
	return withSuffix(s, "")
}

// Leave room for aria2's control file, even after disambiguation.
func withSuffix(s, suffix string) string {
	ext := path.Ext(s)
	if len(ext) > 10 {
		ext = ""
	}
	cut := len(s) - len(ext)
	if limit := 230 - len(suffix) - len(ext); cut > limit {
		cut = limit
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
	}
	return s[:cut] + suffix + ext
}

// folderName is the name of the folder that receives a torrent. A single-file
// torrent is named after its file, whose extension must not end up on a folder.
func (e *Engine) folderName(it *Item) string {
	ext := path.Ext(it.Name)
	lower := strings.ToLower(ext)
	strip := videoExt[lower] != ""
	if audioExt[lower] || bookExt[lower] {
		app, _ := e.Config.Get().InstanceFor(it.Category)
		strip = mediaFile(app.Kind, lower)
	}
	if strip {
		return CleanName(strings.TrimSuffix(it.Name, ext))
	}
	return CleanName(it.Name)
}

// fold gives one key to the composed and decomposed spellings of an accent,
// which some volumes store as the same name.
func fold(s string) string {
	var out []rune
	for _, r := range strings.ToLower(s) {
		switch {
		case !unicode.IsMark(r) && r < utf8.RuneSelf:
			out = append(out, r)
		case !unicode.IsMark(r):
			out = append(out, '?')
		case len(out) > 0:
			out[len(out)-1] = '?'
		}
	}
	return string(out)
}

func (s Settings) excludes(ext string) bool {
	ext = strings.TrimPrefix(ext, ".")
	return slices.Contains(s.IgnoreExt, ext) || len(s.AllowExt) > 0 && !slices.Contains(s.AllowExt, ext)
}

// planFiles turns the remote file list into local relative paths and decides
// which files are worth downloading.
func planFiles(remote []debrid.File, set Settings) []*File {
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
	used, folded := map[string]bool{}, map[string]int{}
	order := make([]int, len(remote))
	for i, p := range parts {
		if sharedRoot {
			p = p[1:] // the torrent's own folder replaces it
		}
		if len(path.Join(p...)) > 512 {
			p = p[len(p)-1:]
		}
		for j := range p[:len(p)-1] {
			used[strings.ToLower(path.Join(p[:j+1]...))] = true
		}
		parts[i], order[i] = p, i
		folded[fold(path.Join(p...))]++
	}
	for _, p := range parts {
		full := path.Join(p...)
		if strings.IndexFunc(full, unicode.IsMark) >= 0 && folded[fold(full)] > 1 {
			sum := sha256.Sum256([]byte(full))
			p[len(p)-1] = withSuffix(p[len(p)-1], fmt.Sprintf(" [%x]", sum[:4]))
		}
	}
	// Keep colliding names stable when a refreshed list arrives out of order.
	slices.SortStableFunc(order, func(a, b int) int { return strings.Compare(remote[a].Path, remote[b].Path) })
	for _, i := range order {
		f, p := remote[i], parts[i]
		original := p[len(p)-1]
		rel := path.Join(p...)
		for n := 1; ; n++ {
			key := strings.ToLower(rel)
			if !used[key] && !used[key+".aria2"] && !used[key+".aria2__temp"] {
				used[key], used[key+".aria2"], used[key+".aria2__temp"] = true, true, true
				break
			}
			suffix := "_"
			if n > 1 {
				suffix = fmt.Sprintf("_%d", n)
			}
			p[len(p)-1] = withSuffix(original, suffix)
			rel = path.Join(p...)
		}

		ext := strings.ToLower(path.Ext(rel))
		if videoExt[ext] != "" {
			isSample[i] = f.Size < sampleMax && sampleRe.MatchString(rel)
			realVideo = realVideo || !isSample[i]
		}
		out[i] = &File{
			ID: f.ID, Path: rel, Size: f.Size, Percent: f.Percent, url: f.URL,
			Skip: set.excludes(ext) || set.MinVideoMB > 0 && videoExt[ext] != "" && f.Size>>20 < int64(set.MinVideoMB),
		}
	}
	if set.SkipSamples && realVideo {
		for i := range out {
			out[i].Skip = out[i].Skip || isSample[i]
		}
	}
	return out
}

// Treat paths read from an old or damaged database as untrusted.
func (it *Item) validPaths() bool {
	if it.StreamID != "" && !validStreamID(it.StreamID) || it.Plex && it.StreamID == "" {
		return false
	}
	for _, name := range []string{it.Folder, it.Stage, it.SaveDir, it.PartDir} {
		if name != "" && (!filepath.IsLocal(name) || filepath.Base(name) != name || name == "..") {
			return false
		}
	}
	for _, f := range it.Files {
		if f == nil || !fs.ValidPath(f.Path) || f.Path == "." || strings.Contains(f.Path, `\`) || !filepath.IsLocal(f.Path) {
			return false
		}
		if f.Link != "" && (!it.Plex || !it.streamVideo(f) || !filepath.IsAbs(f.Link) || filepath.Clean(f.Link) != f.Link) {
			return false
		}
		if f.Strm != "" && (it.Plex || it.StreamID == "" || !fs.ValidPath(f.Strm) || !filepath.IsLocal(f.Strm) || strings.Contains(f.Strm, `\`) || path.Ext(f.Strm) != ".strm" || !it.streamVideo(f)) {
			return false
		}
	}
	return (it.PartDir == "" || strings.HasPrefix(it.PartDir, it.Hash+"-")) && it.Folder != "." && (it.Stage == "" || strings.HasPrefix(it.Stage, ".conveyarr-"))
}

// partial marks a file that Conveyarr created and that still grows.
const partial = "partial"

// stamp recognizes a file. Device and inode numbers cannot: network, btrfs, ZFS
// and merged volumes may change them every time they are mounted.
func stamp(st os.FileInfo) string {
	return fmt.Sprintf("%d:%d", st.Size(), st.ModTime().UnixNano())
}

// Do not follow a link substituted for a file or one of its directories.
func localStat(dir, rel string) (os.FileInfo, error) {
	name := filepath.Join(dir, rel)
	for p := filepath.Dir(name); ; p = filepath.Dir(p) {
		st, err := os.Lstat(p)
		if err != nil {
			return nil, err
		}
		if !st.IsDir() {
			return nil, fmt.Errorf("dossier remplacé : %s", p)
		}
		if p == dir || filepath.Dir(p) == p {
			break
		}
	}
	return os.Lstat(name)
}

func matches(dir string, f *File, id string) bool {
	st, err := localStat(dir, f.Path)
	return err == nil && st.Mode().IsRegular() && st.Size() == f.Size && (id == "" || id == stamp(st))
}

// published reports whether the final folder holds exactly what was prepared,
// which proves that the rename succeeded.
func (it *Item) published() bool {
	found := false
	for _, f := range it.Files {
		if f.Skip {
			continue
		}
		if it.Folder == "" || !f.Done || f.FinalID == "" || !f.matchesOutput(filepath.Join(it.SavePath, it.Folder)) {
			return false
		}
		found = true
	}
	return found
}

// present reports whether a published file is still there. Sonarr moves the
// episodes of a pack one by one, over several days.
func (it *Item) present() bool {
	return slices.ContainsFunc(it.Files, func(f *File) bool {
		_, err := localStat(filepath.Join(it.SavePath, it.Folder), f.output().Path)
		return !f.Skip && !os.IsNotExist(err)
	})
}

func (e *Engine) reservePart(it *Item) error {
	parent := filepath.Join(e.root, incompleteDir)
	if err := os.MkdirAll(parent, 0o777); err != nil {
		return err
	}
	if st, err := os.Lstat(parent); err != nil || !st.IsDir() {
		return fmt.Errorf("dossier temporaire inaccessible : %s", parent)
	}
	err := os.Mkdir(e.partDir(it), 0o777)
	if os.IsExist(err) {
		it.PartDir = it.Hash + "-" + RandomToken(8)
		err = os.Mkdir(e.partDir(it), 0o777)
	}
	return err
}

func (e *Engine) checkPart(it *Item) error {
	dir := e.partDir(it)
	st, err := localStat(filepath.Dir(dir), filepath.Base(dir))
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("dossier remplacé : %s", dir)
	}
	return nil
}

// Reserve the actual name on this volume before another download can use it.
func prepareFile(dir, rel string, ours bool) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.MkdirAll(filepath.Dir(rel), 0o777); err != nil {
		return err
	}
	st, err := localStat(dir, rel)
	tmp, tmpErr := root.Lstat(rel + ".aria2__temp")
	if tmpErr != nil && !os.IsNotExist(tmpErr) {
		return tmpErr
	}
	if tmp != nil && (!ours || !tmp.Mode().IsRegular()) {
		return fmt.Errorf("fichier temporaire conservé : %s.aria2__temp", rel)
	}
	control, controlErr := root.Lstat(rel + ".aria2")
	if controlErr != nil && !os.IsNotExist(controlErr) {
		return controlErr
	}
	if control != nil && (!control.Mode().IsRegular() || err != nil) {
		return fmt.Errorf("fichier de reprise conservé : %s.aria2", rel)
	}
	if os.IsNotExist(err) {
		f, err := root.OpenFile(rel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o666)
		if err != nil {
			return err
		}
		return f.Close()
	}
	if err != nil {
		return err
	}
	// An empty file was reserved just before a crash.
	if !st.Mode().IsRegular() || !ours && st.Size() > 0 {
		return fmt.Errorf("fichier existant conservé : %s", rel)
	}
	return nil
}

func (e *Engine) restoreFiles(it *Item) {
	if it.Folder != "" || it.Phase == Done {
		if it.SaveDir == "" { // absolute paths from previous versions
			it.SaveDir = "."
			if it.SavePath != "" && (filepath.Dir(it.SavePath) == e.root || (it.SavePath != e.root && it.Category != "")) {
				it.SaveDir = filepath.Base(it.SavePath)
			}
		}
		it.SavePath = filepath.Join(e.root, it.SaveDir)
		if it.Removing != nil || it.Phase == Done && it.Imported {
			return
		}
		if it.Phase == Done {
			dir := filepath.Join(it.SavePath, it.Folder)
			for _, f := range it.Files {
				if f.Link == "" && matches(dir, f.output(), "") {
					f.FinalID = ownStamp(dir, f.output())
				}
			}
			if it.lost = !it.present(); it.lost {
				// An application may have imported them meanwhile: arrTick asks.
				if _, ok := it.importer(e.Config.Get()); !ok {
					e.filesLost(it)
				}
			}
			return
		}
		if it.published() {
			it.Phase, it.DoneAt, it.Stage = Done, time.Now(), ""
			return
		}
		if err := e.cleanStage(it); err != nil {
			slog.Warn("copie interrompue conservée", "err", err)
			it.setFailed(FailLocal, "nettoyage de la copie impossible : "+err.Error())
			return
		}
		it.Folder, it.SavePath, it.SaveDir = "", "", ""
	}
	if it.Removing == nil {
		e.checkPartial(it)
	}
}

// filesLost gives up a finished item whose files are all gone.
func (e *Engine) filesLost(it *Item) {
	it.setFailed(FailLocal, "fichiers absents, vérifie le dossier de téléchargement avant de relancer")
	it.Folder, it.SavePath, it.SaveDir, it.DoneAt, it.lost = "", "", "", time.Time{}, false
	e.checkPartial(it)
}

// checkPartial compares the progress with what is really in the incomplete
// folder. The size is enough: a restored copy has other dates.
func (e *Engine) checkPartial(it *Item) {
	dir := e.partDir(it)
	for _, f := range it.Files {
		// An old aria2 result cannot vouch for a restored file.
		it.stopFile(f)
		st, err := localStat(dir, f.Path)
		switch {
		case f.Done && matches(dir, f, ""):
			f.SourceID = ownStamp(dir, f)
		case f.Done || err != nil:
			f.Done, f.Completed = false, 0
		case st.Mode().IsRegular():
			// Older versions, or a crash, did not record who created the file.
			if control, err := localStat(dir, f.Path+".aria2"); err == nil && control.Mode().IsRegular() {
				f.SourceID, f.resumed = partial, true
				if st.Size() < f.Completed {
					f.Completed = 0
				}
			} else if f.SourceID == partial {
				f.Completed = 0
			}
		}
	}
}

func ownStamp(dir string, f *File) string {
	st, err := localStat(dir, f.Path)
	if err != nil {
		return ""
	}
	return stamp(st)
}

// removeFile deletes a file that id still describes, then the directories left
// empty on its path.
func removeFile(dir, rel, id string) error {
	name := filepath.Join(dir, rel)
	st, err := localStat(dir, rel)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err == nil {
		if !st.Mode().IsRegular() || id == "" || id != partial && id != stamp(st) {
			slog.Warn("fichier non identifié ou modifié conservé", "fichier", name)
			return nil
		}
		if err := os.Remove(name); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	removeParents(dir, name)
	return nil
}

func removeParents(dir, name string) {
	for p := filepath.Dir(name); p != dir; p = filepath.Dir(p) {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			break
		}
	}
}

func removeEmpty(dir string) error {
	st, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("dossier remplacé : %s", dir)
	}
	if err := os.Remove(dir); err != nil && !os.IsNotExist(err) {
		if !errors.Is(err, syscall.ENOTEMPTY) && !errors.Is(err, syscall.EEXIST) {
			return err
		}
		slog.Warn("dossier non vide conservé", "dossier", dir)
	}
	return nil
}

// cleanStage undoes an interrupted publication. The random name proves that the
// folder is ours. A file that was moved there goes back to its place.
func (e *Engine) cleanStage(it *Item) error {
	if it.Stage == "" {
		return nil
	}
	stage, part := filepath.Join(it.SavePath, it.Stage), e.partDir(it)
	for _, f := range it.Files {
		if f.Skip {
			continue
		}
		if _, err := localStat(part, f.Path); it.StreamID == "" && os.IsNotExist(err) && matches(stage, f, "") {
			dst := filepath.Join(part, f.Path)
			if err := os.MkdirAll(filepath.Dir(dst), 0o777); err != nil {
				return err
			}
			if err := os.Rename(filepath.Join(stage, f.Path), dst); err != nil {
				return err
			}
		}
		if err := f.removeOutput(stage, partial); err != nil {
			return err
		}
		f.FinalID = ""
		if it.StreamID != "" {
			f.Done = false
		}
	}
	if err := removeEmpty(stage); err != nil {
		return err
	}
	it.Stage, it.Folder, it.SavePath, it.SaveDir = "", "", "", ""
	return nil
}

// cleanPart removes the downloads from the incomplete folder, or only the
// unfinished ones.
func (e *Engine) cleanPart(it *Item, finished bool) error {
	dir := e.partDir(it)
	for _, f := range it.Files {
		if f.SourceID == "" || !finished && (f.Done || f.SourceID != partial) {
			continue
		}
		if f.SourceID == partial {
			if err := removeFile(dir, f.Path+".aria2", partial); err != nil {
				return err
			}
		}
		if err := removeFile(dir, f.Path, f.SourceID); err != nil {
			return err
		}
	}
	return removeEmpty(dir)
}

func (e *Engine) deleteFiles(it *Item, deleteFiles bool) error {
	if !it.published() {
		if err := e.cleanStage(it); err != nil {
			return err
		}
	}
	dir := filepath.Join(it.SavePath, it.Folder)
	if !deleteFiles {
		if it.Folder == "" {
			dir = e.partDir(it)
			if err := e.cleanPart(it, false); err != nil {
				return err
			}
		}
		if _, err := os.Lstat(dir); err == nil {
			slog.Info("fichiers conservés", "dossier", dir)
		}
		return nil
	}
	if it.Folder != "" {
		for _, f := range it.Files {
			if f.Skip {
				continue
			}
			if err := f.removeOutput(dir, f.FinalID); err != nil {
				return err
			}
		}
		if err := removeEmpty(dir); err != nil {
			return err
		}
	}
	return e.cleanPart(it, true)
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	if err := d.Sync(); !errors.Is(err, syscall.EINVAL) && !errors.Is(err, syscall.ENOTSUP) {
		return err
	}
	return nil // not available on this volume
}

var link = os.Link

// Build the exact inventory on the destination volume. With hard links, the
// sources stay until the rename and its database entry have both succeeded.
func stageFile(src, dst string, f *File) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o777); err != nil {
		return err
	}
	err := link(src, dst)
	if err != nil && !os.IsExist(err) {
		// Some volumes have no hard links: moving is still instant.
		err = os.Rename(src, dst)
	}
	if err == nil {
		f.FinalID = f.SourceID
		return nil
	}
	if !errors.Is(err, syscall.EXDEV) {
		return err
	}
	f.FinalID = partial
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	return out.Close()
}

func copyFile(src, dst string, f *File) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	from, err := in.Stat()
	if err != nil || stamp(from) != f.SourceID {
		return fmt.Errorf("source modifiée : %s", src)
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err := errors.Join(err, out.Chmod(from.Mode().Perm()), out.Sync(), out.Close()); err != nil {
		return err
	}
	if st, err := in.Stat(); err != nil || stamp(st) != f.SourceID {
		return fmt.Errorf("source modifiée pendant la copie : %s", src)
	}
	// Only a closed file has its last date on every volume.
	st, err := os.Lstat(dst)
	if err != nil {
		return err
	}
	f.FinalID = stamp(st)
	return nil
}
