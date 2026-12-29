package engine

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// rclone may call back into PROPFIND on this very server during any stat.
// Show the planned entries for the check without committing a playable title.
func (e *Engine) checkMount(it *Item, s *stream, set Settings, plan []*File) error {
	e.mounting[s.ID] = s
	e.mu.Unlock()
	it.diskMu.Unlock()
	ready := set.WebDAVHash != "" && e.WebDAVMounted(set.WebDAVMount)
	if ready {
		for i := range s.Files {
			st, err := localStat(set.WebDAVMount, filepath.Join(s.ID, s.davName(i)))
			if err != nil || !st.Mode().IsRegular() || st.Size() != s.Files[i].Size {
				ready = false
				break
			}
		}
	}
	it.diskMu.Lock()
	e.mu.Lock()
	delete(e.mounting, s.ID)
	if e.items[it.Hash] != it || it.Removing != nil || it.Paused || e.ctx.Err() != nil {
		return errPaused
	}
	if !slices.Equal(it.Files, plan) || it.Phase != Local || it.Category != s.Category || it.Account != s.Account {
		return errors.New("transfert modifié pendant la publication")
	}
	current := e.Config.Get()
	if !ready || current.WebDAVMount != set.WebDAVMount || current.WebDAVHash != set.WebDAVHash {
		it.notice = "En attente du montage WebDAV et des vidéos. Vérifie rclone et le chemin dans les réglages."
		it.nextTry = time.Now().Add(10 * time.Second)
		return errPaused
	}
	return nil
}

func stageLink(dir string, f *File) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.MkdirAll(filepath.Dir(f.Path), 0777); err != nil {
		return err
	}
	return root.Symlink(f.Link, f.Path)
}

// Never follow a published link, even when its mount has since disappeared.
func (f *File) matchesOutput(dir string) bool {
	if f.Link == "" {
		return matches(dir, f.output(), f.FinalID)
	}
	st, err := localStat(dir, f.Path)
	if err != nil || st.Mode()&os.ModeSymlink == 0 || f.FinalID != "" && stamp(st) != f.FinalID {
		return false
	}
	dst, err := os.Readlink(filepath.Join(dir, f.Path))
	return err == nil && dst == f.Link
}

func (f *File) removeOutput(dir, id string) error {
	if f.Link == "" {
		return removeFile(dir, f.output().Path, id)
	}
	if !f.matchesOutput(dir) || id == "" {
		return nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.Remove(f.Path); err != nil && !os.IsNotExist(err) {
		return err
	}
	removeParents(dir, filepath.Join(dir, f.Path))
	return nil
}
