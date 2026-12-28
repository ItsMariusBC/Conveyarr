package engine

import (
	"cmp"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/aria2"
	"github.com/ItsMariusBC/Conveyarr/internal/debridlink"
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
			if !f.ready() || f.gid != "" || f.url == "" || now.Before(f.next) {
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
	r.it.diskMu.Lock()
	defer r.it.diskMu.Unlock()
	e.mu.Lock()
	if e.items[r.it.Hash] != r.it || !slices.Contains(r.it.Files, r.f) {
		e.mu.Unlock()
		return
	}
	err := e.checkPart(r.it)
	if os.IsNotExist(err) { // restored configuration without the downloads
		if err = e.reservePart(r.it); err == nil {
			err = e.save(r.it)
		}
	}
	dir, rel, ours := e.partDir(r.it), r.f.Path, r.f.SourceID == partial
	path, url := e.partPath(r.it, r.f), r.f.url
	e.mu.Unlock()

	if err == nil {
		err = prepareFile(dir, rel, ours)
	}
	if err != nil {
		e.mu.Lock()
		r.it.setFailed(FailLocal, "préparation du fichier impossible : "+err.Error())
		e.save(r.it)
		e.mu.Unlock()
		slog.Error("fichier de téléchargement inaccessible", "err", err)
		return
	}
	e.mu.Lock()
	r.f.SourceID = partial
	e.mu.Unlock()
	gid, err := e.Aria.Add(e.ctx, url, filepath.Dir(path), filepath.Base(path), set.Tuning())
	e.mu.Lock()
	switch {
	case aria2.Rejected(err):
		e.fileFailed(r.it, r.f, "", "lien de téléchargement refusé par aria2")
		e.mu.Unlock()
	case err != nil:
		r.f.next = time.Now().Add(5 * time.Second)
		e.mu.Unlock()
		slog.Warn("aria2 a refusé le fichier", "fichier", r.f.Path, "err", err)
	case e.items[r.it.Hash] != r.it || r.it.Phase == Failed: // deleted meanwhile
		e.mu.Unlock()
		e.Aria.Remove(e.ctx, gid)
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
	st, err := localStat(e.partDir(it), f.Path)
	if err != nil || !st.Mode().IsRegular() {
		e.fileFailed(it, f, "", "fichier introuvable après téléchargement, vérifie le dossier partagé avec aria2")
		return
	}
	if st.Size() != f.Size {
		// Keep the response until the next list request confirms its size.
		f.received, f.url, f.Completed = stamp(st), "", 0
		it.notice = fmt.Sprintf("taille inattendue : %d octets au lieu de %d", st.Size(), f.Size)
		kick(e.kickRemote)
		return
	}
	f.Completed, f.Done, f.retries, f.sizeRetried = f.Size, true, 0, false
	f.SourceID = stamp(st)
	e.save(it)
}

func (e *Engine) refreshFile(it *Item, f *File, remote debridlink.File) {
	f.ID, f.Percent, f.url = remote.ID, remote.Percent, remote.URL
	dir := e.partDir(it)
	if remote.Size > 0 && remote.Size != f.Size {
		if f.Done && matches(dir, f, f.SourceID) {
			f.SourceID = partial
		}
		f.Size, f.Done, f.Completed = remote.Size, false, 0
	}
	if f.received == "" {
		return
	}
	received := f.received
	f.received = ""
	st, err := localStat(dir, f.Path)
	if err == nil && st.Mode().IsRegular() && stamp(st) == received {
		if st.Size() == f.Size {
			e.fileComplete(it, f)
			return
		}
		if f.sizeRetried {
			it.setFailed(FailLocal, fmt.Sprintf("%s : taille inattendue après deux essais, %d octets au lieu de %d", f.Path, st.Size(), f.Size))
			return
		}
	}
	f.sizeRetried = true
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

// finalize publishes a complete inventory with one rename.
func (e *Engine) finalize(it *Item) {
	it.diskMu.Lock()
	defer it.diskMu.Unlock()
	e.mu.Lock()
	if e.items[it.Hash] != it || it.Phase != Local {
		e.mu.Unlock()
		return
	}
	err := e.publish(it)
	it.busy = false
	if err != nil {
		if cleanErr := e.cleanStage(it); cleanErr != nil {
			slog.Warn("copie interrompue conservée", "err", cleanErr)
		}
		it.setFailed(FailLocal, "publication impossible : "+err.Error())
		slog.Error("publication impossible", "nom", it.Name, "err", err)
		e.save(it)
		e.mu.Unlock()
		return
	}
	it.Stage, it.Phase, it.DoneAt, it.notice = "", Done, time.Now(), ""
	if err := e.save(it); err != nil {
		// The saved plan identifies the published directory on restart.
		it.setFailed(FailLocal, "publication à vérifier : "+err.Error())
		e.mu.Unlock()
		return
	}
	total, _ := it.size()
	slog.Info("téléchargement terminé", "nom", it.Name, "dossier", filepath.Join(it.SavePath, it.Folder), "vitesse moyenne", rate(total, it.DoneAt.Sub(it.LocalStartAt)))
	kick(e.kickArr)
	e.mu.Unlock()

	if err := syncDir(it.SavePath); err != nil {
		slog.Warn("synchronisation impossible, source conservée", "err", err)
		return
	}
	if err := e.cleanPart(it); err != nil {
		slog.Warn("source conservée après publication", "err", err)
	}
}

// Called with mu held. Only the final rename makes the folder visible.
func (e *Engine) publish(it *Item) error {
	if it.published() {
		return nil
	}
	if err := e.cleanStage(it); err != nil {
		return err
	}
	if err := e.checkPart(it); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := e.addCategory(it.Category); err != nil {
		return err
	}
	src, base := e.partDir(it), e.categoryPath(it.Category)
	name := folderName(it.Name)
	for n := 1; ; n++ {
		_, err := os.Lstat(filepath.Join(base, name))
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if os.IsNotExist(err) && !e.reserved(it, base, name) {
			break
		}
		name = fmt.Sprintf("%s [%s]", folderName(it.Name), it.Hash[:8])
		if n > 1 {
			name = fmt.Sprintf("%s [%s-%d]", folderName(it.Name), it.Hash[:8], n)
		}
	}
	it.SavePath, it.Folder, it.Stage = base, name, ".conveyarr-"+RandomToken(16)
	it.SaveDir, _ = filepath.Rel(e.root, base)
	// Save the place first: a crash must not leave an unknown hidden folder.
	if err := e.save(it); err != nil {
		return err
	}
	tmp := filepath.Join(base, it.Stage)
	if err := os.Mkdir(tmp, 0o777); err != nil {
		return err
	}

	var copies []*File
	for _, f := range it.Files {
		if f.Skip {
			continue
		}
		if !f.Done || !matches(src, f, f.SourceID) {
			f.Done, f.Completed = false, 0
			return fmt.Errorf("fichier absent ou modifié : %s", f.Path)
		}
		from := filepath.Join(src, f.Path)
		if err := stageFile(from, filepath.Join(tmp, f.Path), f); err != nil {
			return err
		}
		if f.FinalID == partial {
			copies = append(copies, f)
		}
	}
	if err := e.save(it); err != nil {
		return err
	}
	if len(copies) != 0 {
		plan := slices.Clone(it.Files)
		for _, f := range copies {
			copy := *f
			e.mu.Unlock()
			err := copyFile(filepath.Join(src, copy.Path), filepath.Join(tmp, copy.Path), &copy)
			e.mu.Lock()
			if err != nil {
				return err
			}
			if !slices.Equal(plan, it.Files) || it.Phase != Local {
				return fmt.Errorf("liste de fichiers modifiée pendant la copie")
			}
			f.FinalID = copy.FinalID
		}
		if err := e.save(it); err != nil {
			return err
		}
	}
	found := false
	for _, f := range it.Files {
		if !f.Skip && !matches(tmp, f, f.FinalID) {
			return fmt.Errorf("copie incomplète : %s", f.Path)
		}
		found = found || !f.Skip
	}
	if !found {
		return errors.New("aucun fichier terminé")
	}
	return os.Rename(tmp, filepath.Join(base, name))
}

func (e *Engine) reserved(it *Item, base, name string) bool {
	if base == e.root {
		if strings.EqualFold(name, incompleteDir) {
			return true
		}
		for _, c := range e.categories {
			if strings.EqualFold(c, name) {
				return true
			}
		}
	}
	for _, o := range e.items {
		if o != it && o.SavePath == base && strings.EqualFold(o.Folder, name) {
			return true
		}
	}
	return false
}

func rate(n int64, d time.Duration) string {
	return fmt.Sprintf("%.1f Mo/s", float64(n)/1e6/max(d.Seconds(), 0.001))
}
