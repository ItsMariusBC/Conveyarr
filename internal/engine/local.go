package engine

import (
	"cmp"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	maxRetries  = 8
	diskReserve = 512 << 20
)

type ref struct {
	it *Item
	f  *File
}

// localTick follows aria2 and feeds it.
func (e *Engine) localTick() {
	set := e.Config.Get()

	e.mu.Lock()
	refs := map[string]ref{}
	var gids []string
	for _, it := range e.items {
		for _, f := range it.Files {
			if f.gid != "" {
				refs[f.gid] = ref{it, f}
				gids = append(gids, f.gid)
			}
		}
	}
	e.mu.Unlock()

	statuses, err := e.Aria.Statuses(e.ctx, gids)
	if err != nil {
		return // aria2 is restarting
	}

	var forget, stop []string
	busy := 0
	var pending int64
	e.mu.Lock()
	for gid, r := range refs {
		it, f, st := r.it, r.f, statuses[gid]
		if f.gid != gid {
			continue // deleted meanwhile
		}
		f.speed, f.conns = st.Speed, st.Conns
		if it.Paused {
			f.speed, f.conns = 0, 0 // aria2's average takes a while to drop
		}
		if st.Completed > 0 {
			f.Completed = st.Completed
		}
		switch {
		case st.Missing || st.State == "removed":
			f.gid = "" // aria2 restarted: queue it again, it resumes
		case st.State == "complete":
			f.gid, f.speed, f.conns = "", 0, 0
			forget = append(forget, gid)
			e.fileComplete(it, f)
		case st.State == "error":
			f.gid, f.speed, f.conns = "", 0, 0
			forget = append(forget, gid)
			stop = append(stop, e.fileFailed(it, f, st.ErrorCode, st.ErrorText)...)
		case !it.Paused:
			busy++
			pending += e.missingSpace(it, f)
		}
	}
	var finished []*Item
	for _, it := range e.items {
		if it.Phase == Local && !it.busy && !slices.ContainsFunc(it.Files, func(f *File) bool { return !f.Skip && !f.Done }) {
			it.busy = true
			finished = append(finished, it)
		}
	}
	starts := e.nextFiles(set.MaxConcurrent+2-busy, pending)
	e.mu.Unlock()

	for _, gid := range forget {
		e.Aria.Forget(e.ctx, gid)
	}
	for _, gid := range stop {
		e.Aria.Remove(e.ctx, gid)
	}
	for _, it := range finished {
		e.wg.Go(func() { e.finalize(it) })
	}
	for _, r := range starts {
		e.start(r, set)
	}
}

// nextFiles picks the files to queue, by item priority. aria2 only holds a few
// more files than it can download at once, so priorities keep their effect.
func (e *Engine) nextFiles(slots int, pending int64) []ref {
	if slots <= 0 {
		return nil
	}
	var items []*Item
	for _, it := range e.items {
		if (it.Phase == Remote || it.Phase == Local) && !it.Paused && !it.busy {
			items = append(items, it)
		}
	}
	slices.SortFunc(items, byPriority)
	free, _ := diskSpace(e.root)
	now := time.Now()
	var out []ref
	for _, it := range items {
		// Queue the big files first: subtitles then fill the last slots.
		files := slices.Clone(it.Files)
		slices.SortStableFunc(files, func(a, b *File) int { return cmp.Compare(b.Size, a.Size) })
		for _, f := range files {
			if len(out) >= slots {
				return out
			}
			if !f.ready() || f.gid != "" || (f.url == "" && f.Size > 0) || now.Before(f.next) {
				continue
			}
			left := e.missingSpace(it, f)
			if free >= 0 && free-pending < left+diskReserve {
				it.notice = "espace disque insuffisant"
				f.next = now.Add(30 * time.Second)
				continue
			}
			pending += left
			it.notice = ""
			if it.LocalStartAt.IsZero() {
				it.LocalStartAt = now
			}
			out = append(out, ref{it, f})
		}
	}
	return out
}

// missingSpace returns what a file will still take from the disk. aria2 may
// have reserved its full size already, whatever was downloaded.
func (e *Engine) missingSpace(it *Item, f *File) int64 {
	return max(0, f.Size-allocated(e.partPath(it, f)))
}

func (e *Engine) start(r ref, set Settings) {
	e.mu.Lock()
	path, url, size := e.partPath(r.it, r.f), r.f.url, r.f.Size
	e.mu.Unlock()

	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		e.mu.Lock()
		r.it.setFailed(FailLocal, "création du dossier impossible : "+err.Error())
		e.save(r.it)
		e.mu.Unlock()
		slog.Error("dossier de téléchargement inaccessible", "err", err)
		return
	}
	if size == 0 {
		err := os.WriteFile(path, nil, 0o666)
		e.mu.Lock()
		r.f.Done = err == nil
		e.mu.Unlock()
		return
	}
	gid, err := e.Aria.Add(e.ctx, url, filepath.Dir(path), filepath.Base(path), set.Tuning())
	e.mu.Lock()
	switch {
	case err != nil:
		r.f.next = time.Now().Add(5 * time.Second)
		e.mu.Unlock()
		slog.Warn("aria2 a refusé le fichier", "fichier", r.f.Path, "err", err)
	case e.items[r.it.Hash] != r.it || r.it.Phase == Failed: // deleted meanwhile
		e.mu.Unlock()
		e.Aria.Remove(e.ctx, gid)
		if e.item(r.it.Hash) == nil {
			os.RemoveAll(e.incompletePath(r.it.Hash))
		}
	default:
		r.f.gid = gid
		paused := r.it.Paused
		e.mu.Unlock()
		if paused {
			e.Aria.Pause(e.ctx, gid)
		}
	}
}

func (e *Engine) item(hash string) *Item {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.items[hash]
}

func (e *Engine) fileComplete(it *Item, f *File) {
	st, err := os.Stat(e.partPath(it, f))
	if err != nil {
		e.fileFailed(it, f, "", "fichier introuvable après téléchargement, vérifie le dossier partagé avec aria2")
		return
	}
	// An error page served with status 200 must not end up in the library.
	if diff := st.Size() - f.Size; f.Size > 0 && max(diff, -diff) > f.Size/100 {
		os.Remove(e.partPath(it, f))
		e.fileFailed(it, f, "", fmt.Sprintf("taille inattendue : %d octets au lieu de %d", st.Size(), f.Size))
		return
	}
	f.Size, f.Completed, f.Done, f.retries = st.Size(), st.Size(), true, 0
	e.save(it)
}

// fileFailed schedules a new attempt with a fresh link. It returns the aria2
// downloads to stop when the item is given up.
func (e *Engine) fileFailed(it *Item, f *File, code, msg string) (stop []string) {
	if code == "9" { // disk full
		it.notice = "espace disque insuffisant"
		f.next = time.Now().Add(time.Minute)
		return nil
	}
	f.retries++
	f.url = "" // the link may have expired: ask for a new one
	f.next = time.Now().Add(min(3*time.Second<<min(f.retries, 7), 5*time.Minute))
	kick(e.kickRemote)
	msg = strings.TrimSpace(msg)
	if msg == "" {
		msg = "erreur aria2 " + code
	}
	slog.Warn("téléchargement interrompu", "fichier", f.Path, "essai", f.retries, "raison", msg)
	if f.retries <= maxRetries {
		it.notice = msg
		return nil
	}
	it.setFailed(FailLocal, fmt.Sprintf("%s : %s", f.Path, msg))
	for _, o := range it.Files {
		if o.gid != "" {
			stop = append(stop, o.gid)
			o.gid, o.speed, o.conns = "", 0, 0
		}
	}
	e.save(it)
	return stop
}

// finalize moves a complete download to its category folder in one step, so
// that nobody sees a partial folder.
func (e *Engine) finalize(it *Item) {
	e.mu.Lock()
	hash, src := it.Hash, e.incompletePath(it.Hash)
	base, name := e.CategoryPath(it.Category), folderName(it.Name)
	taken := func(n string) bool {
		for _, o := range e.items {
			if o != it && o.SavePath == base && o.Folder == n {
				return true
			}
		}
		_, err := os.Lstat(filepath.Join(base, n))
		return err == nil
	}
	moved := false
	if it.Folder != "" {
		// Conveyarr stopped during the move: the reserved name tells whether it
		// was over.
		base, name = it.SavePath, it.Folder
		_, err := os.Lstat(filepath.Join(base, name))
		moved = err == nil // it only appears once complete
	} else {
		free := name
		for n := 1; taken(free); n++ {
			free = fmt.Sprintf("%s [%s]", name, hash[:8])
			if n > 1 {
				free = fmt.Sprintf("%s [%s-%d]", name, hash[:8], n)
			}
		}
		name = free
		it.SavePath, it.Folder = base, name
		e.save(it)
	}
	e.mu.Unlock()

	dst := filepath.Join(base, name)
	var err error
	if moved {
		os.RemoveAll(src)
	} else {
		err = moveDir(src, dst)
	}

	e.mu.Lock()
	it.busy = false
	if err != nil {
		it.SavePath, it.Folder = "", ""
		it.setFailed(FailLocal, "déplacement impossible : "+err.Error())
		slog.Error("déplacement impossible", "nom", it.Name, "err", err)
	} else {
		it.Phase, it.DoneAt, it.notice = Done, time.Now(), ""
		total, _ := it.size()
		slog.Info("téléchargement terminé", "nom", it.Name, "dossier", dst, "vitesse moyenne", rate(total, it.DoneAt.Sub(it.LocalStartAt)))
	}
	e.save(it)
	deleted := e.items[hash] != it
	e.mu.Unlock()
	if deleted {
		os.RemoveAll(dst)
	}
	kick(e.kickArr)
}

func rate(n int64, d time.Duration) string {
	return fmt.Sprintf("%.1f Mo/s", float64(n)/1e6/max(d.Seconds(), 0.001))
}
