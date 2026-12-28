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
	order := make([]int, len(remote))
	for i, p := range parts {
		if sharedRoot {
			p = p[1:] // the torrent's own folder replaces it
		}
		if len(path.Join(p...)) > 512 {
			p = p[len(p)-1:]
		}
		for j, part := range p {
			// A volume may fold a decomposed spelling onto a composed one.
			if strings.IndexFunc(part, unicode.IsMark) >= 0 {
				sum := sha256.Sum256([]byte(part))
				p[j] = withSuffix(part, fmt.Sprintf(" [%x]", sum[:4]))
			}
			if j < len(p)-1 {
				used[strings.ToLower(path.Join(p[:j+1]...))] = true
			}
		}
		parts[i], order[i] = p, i
	}
	// Keep colliding names stable when a refreshed list arrives out of order.
	slices.SortStableFunc(order, func(a, b int) int { return strings.Compare(remote[a].Path, remote[b].Path) })
	for _, i := range order {
		f, p := remote[i], parts[i]
		original := p[len(p)-1]
		rel := path.Join(p...)
		for n := 1; ; n++ {
			key := strings.ToLower(rel)
			if !used[key] && !used[key+".aria2"] {
				used[key], used[key+".aria2"] = true, true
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

// Treat paths read from an old or damaged database as untrusted.
func (it *Item) validPaths() bool {
	for _, name := range []string{it.Folder, it.Stage, it.SaveDir, it.PartDir} {
		if name != "" && (!filepath.IsLocal(name) || filepath.Base(name) != name || name == "..") {
			return false
		}
	}
	for _, f := range it.Files {
		if f == nil || !fs.ValidPath(f.Path) || f.Path == "." || strings.Contains(f.Path, `\`) || !filepath.IsLocal(f.Path) {
			return false
		}
	}
	return (it.PartDir == "" || strings.HasPrefix(it.PartDir, it.Hash+"-")) && it.Folder != "." && (it.Stage == "" || strings.HasPrefix(it.Stage, ".conveyarr-"))
}

func stamp(st os.FileInfo) string {
	return fmt.Sprintf("%s:%d:%d", fileID(st), st.Size(), st.ModTime().UnixNano())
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

func (it *Item) published() bool {
	if it.Folder == "" {
		return false
	}
	dir := filepath.Join(it.SavePath, it.Folder)
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || (it.FolderID != "" && fileID(st) != it.FolderID) {
		return false
	}
	// A reservation alone never proves that a rename succeeded.
	if it.Phase != Done && it.FolderID == "" {
		return false
	}
	found := false
	for _, f := range it.Files {
		if !f.Skip {
			if !f.Done || !matches(dir, f, f.FinalID) {
				return false
			}
			found = true
		}
	}
	return found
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
	if err != nil {
		return err
	}
	st, err := os.Lstat(e.partDir(it))
	if err != nil {
		return err
	}
	it.PartID = fileID(st)
	return nil
}

// A restored configuration may have no working directory on this volume.
func (e *Engine) preparePart(it *Item) error {
	dir := e.partDir(it)
	st, err := localStat(filepath.Dir(dir), filepath.Base(dir))
	if os.IsNotExist(err) {
		if err := e.reservePart(it); err != nil {
			return err
		}
		return e.save(it)
	}
	if err != nil {
		return err
	}
	if !st.IsDir() || it.PartID != "" && fileID(st) != it.PartID {
		return fmt.Errorf("dossier remplacé : %s", dir)
	}
	return nil
}

// Reserve the actual name on this volume before another download can use it.
func prepareFile(dir, rel, source string) (string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if err := root.MkdirAll(filepath.Dir(rel), 0o777); err != nil {
		return "", err
	}
	st, err := localStat(dir, rel)
	control, controlErr := root.Lstat(rel + ".aria2")
	if controlErr != nil && !os.IsNotExist(controlErr) {
		return "", controlErr
	}
	if control != nil && (!control.Mode().IsRegular() || err != nil) {
		return "", fmt.Errorf("fichier de reprise conservé : %s.aria2", rel)
	}
	if os.IsNotExist(err) {
		f, err := root.OpenFile(rel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o666)
		if err != nil {
			return "", err
		}
		st, err := f.Stat()
		if err := errors.Join(err, f.Close()); err != nil {
			return "", err
		}
		return fileID(st), nil
	}
	if err != nil {
		return "", err
	}
	if !st.Mode().IsRegular() || source == "" || fileID(st) != source {
		return "", fmt.Errorf("fichier existant conservé : %s", rel)
	}
	return source, nil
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
		if it.published() {
			if it.Phase != Done {
				it.Phase, it.DoneAt = Done, time.Now()
			}
			it.Stage = ""
			return
		}
		if it.Phase == Done {
			it.setFailed(FailLocal, "fichiers absents ou modifiés, vérifie le dossier de téléchargement avant de relancer")
			it.DoneAt = time.Time{}
		}
		if err := it.cleanStage(); err != nil {
			slog.Warn("copie interrompue conservée", "err", err)
			it.setFailed(FailLocal, "nettoyage de la copie impossible : "+err.Error())
			return
		}
		it.Folder, it.SavePath, it.SaveDir, it.FolderID = "", "", "", ""
	}
	if it.Removing != nil {
		return
	}
	for _, f := range it.Files {
		if f.Done && !matches(e.partDir(it), f, f.SourceID) {
			f.Done, f.Completed = false, 0
		} else if !f.Done {
			st, err := localStat(e.partDir(it), f.Path)
			if err != nil {
				f.Completed = 0
			} else if f.SourceID == "" && st.Mode().IsRegular() {
				// Older databases did not record the inode of partial files.
				if control, err := localStat(e.partDir(it), f.Path+".aria2"); err == nil && control.Mode().IsRegular() {
					f.SourceID = fileID(st)
				}
			}
		}
	}
}

// Remove only known files, then empty directories on their path.
func removeFile(dir, rel, id string) error {
	name := filepath.Join(dir, rel)
	st, err := localStat(dir, rel)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || fileID(st) == "" || (id != stamp(st) && id != fileID(st)) {
		slog.Warn("fichier non identifié ou modifié conservé", "fichier", name)
		return nil
	}
	if err := os.Remove(name); err != nil && !os.IsNotExist(err) {
		return err
	}
	for p := filepath.Dir(name); p != dir; p = filepath.Dir(p) {
		if err := os.Remove(p); err != nil {
			break
		}
	}
	return nil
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

func (it *Item) cleanStage() error {
	if it.Stage == "" {
		return nil
	}
	err := it.cleanFolder(filepath.Join(it.SavePath, it.Stage), it.FolderID, false)
	if err == nil {
		it.Stage = ""
	}
	return err
}

func (it *Item) cleanFolder(dir, id string, partial bool) error {
	st, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !st.IsDir() || id == "" || fileID(st) != id {
		slog.Warn("dossier non identifié conservé", "dossier", dir)
		return nil
	}
	for _, f := range it.Files {
		if f.Skip {
			continue
		}
		want := f.FinalID
		if partial {
			want = f.SourceID
			if f.ControlID != "" {
				if err := removeFile(dir, f.Path+".aria2", f.ControlID); err != nil {
					return err
				}
			}
		}
		if err := removeFile(dir, f.Path, want); err != nil {
			return err
		}
	}
	return removeEmpty(dir)
}

func (e *Engine) deleteFiles(it *Item, deleteFiles bool) error {
	if err := it.cleanStage(); err != nil {
		return err
	}
	if !deleteFiles {
		dir := e.partDir(it)
		if it.Folder != "" && it.Phase == Done {
			dir = filepath.Join(it.SavePath, it.Folder)
		}
		slog.Info("fichiers conservés", "dossier", dir)
		return nil
	}
	if it.Folder != "" {
		if err := it.cleanFolder(filepath.Join(it.SavePath, it.Folder), it.FolderID, false); err != nil {
			return err
		}
	}
	return it.cleanFolder(e.partDir(it), it.PartID, true)
}

// Only publish paths created for this plan, even if the directory changed
// while a copy was in progress.
func (it *Item) checkStage(dir string) error {
	expected := make(map[string]bool)
	for _, f := range it.Files {
		if f.Skip {
			continue
		}
		if !matches(dir, f, f.FinalID) {
			return fmt.Errorf("copie incomplète : %s", f.Path)
		}
		for p := filepath.Join(dir, f.Path); p != dir; p = filepath.Dir(p) {
			expected[p] = true
		}
	}
	if len(expected) == 0 {
		return errors.New("aucun fichier terminé")
	}
	return filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p != dir && !expected[p] {
			return fmt.Errorf("fichier inattendu : %s", p)
		}
		return nil
	})
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// Build the exact inventory on the destination volume. Keep the sources until
// the rename and its database entry have both succeeded.
func stageFile(src, dst string, f *File) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o777); err != nil {
		return err
	}
	err := os.Link(src, dst)
	if err == nil {
		f.FinalID = f.SourceID
		return nil
	}
	if !errors.Is(err, syscall.EXDEV) && !errors.Is(err, syscall.ENOTSUP) && !errors.Is(err, syscall.EPERM) {
		return err
	}
	// Reserve the inode before copying so an interrupted copy can be removed.
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	st, err := out.Stat()
	if err != nil {
		out.Close()
		return err
	}
	f.FinalID = fileID(st)
	return out.Close()
}

func copyFile(src, dst string, f *File) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	from, err := in.Stat()
	if err != nil || stamp(from) != f.SourceID {
		return fmt.Errorf("source modifiée : %s", src)
	}
	out, err := os.OpenFile(dst, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, out.Close()) }()
	if st, err := out.Stat(); err != nil || fileID(st) != f.FinalID || st.Size() != 0 {
		return fmt.Errorf("copie modifiée : %s", dst)
	}
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	if st, err := in.Stat(); err != nil || stamp(st) != f.SourceID {
		return fmt.Errorf("source modifiée pendant la copie : %s", src)
	}
	if err := out.Chmod(from.Mode().Perm()); err != nil {
		return err
	}
	if err := out.Sync(); err != nil {
		return err
	}
	st, err := out.Stat()
	if err != nil {
		return err
	}
	f.FinalID = stamp(st)
	return nil
}
