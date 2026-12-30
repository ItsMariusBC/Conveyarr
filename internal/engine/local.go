package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/aria2"
	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

const (
	maxRetries  = 8
	diskReserve = 512 << 20
)

type ref struct {
	it *Item
	f  *File
}

// syncAria runs before scheduling: an external aria2 may restore its own queue.
func (e *Engine) syncAria() error {
	session, err := e.Aria.Session(e.ctx)
	if err != nil || session == e.ariaSession {
		return err
	}
	if err := e.Aria.PurgeUnder(e.ctx, filepath.Join(e.root, incompleteDir)); err != nil {
		return err
	}
	if err := e.Aria.ApplyTuning(e.ctx, e.Config.Get().Tuning()); err != nil {
		return err
	}
	e.mu.Lock()
	e.ariaSession = session
	pending := map[*Item]bool{}
	for _, it := range e.items {
		if it.Removing != nil {
			pending[it] = *it.Removing
		}
	}
	e.mu.Unlock()
	for it, files := range pending {
		if err := e.deleteItem(it, files); err != nil {
			slog.Error("retrait à reprendre", "err", err)
		}
	}
	return nil
}

// localTick follows aria2 and feeds it.
func (e *Engine) localTick() {
	set := e.Config.Get()

	e.mu.Lock()
	refs := map[string]ref{}
	var gids []string
	for _, it := range e.items {
		for _, f := range it.Files {
			if f.GID != "" {
				refs[f.GID] = ref{it, f}
				gids = append(gids, f.GID)
			}
		}
	}
	e.mu.Unlock()

	statuses, err := e.Aria.Statuses(e.ctx, gids)
	if err != nil {
		slog.Warn("suivi des téléchargements aria2 incomplet", "err", err)
	}

	var forget []string
	var pause []ref
	busy := 0
	var pending int64
	e.mu.Lock()
	for gid, r := range refs {
		it, f := r.it, r.f
		if e.items[it.Hash] != it || f.GID != gid {
			continue // deleted meanwhile
		}
		st, known := statuses[gid]
		f.ariaState = st.State
		if !known {
			busy++
			pending += e.missingSpace(it, f)
			continue
		}
		f.speed, f.conns = st.Speed, st.Conns
		if st.State == "paused" {
			f.speed, f.conns = 0, 0 // aria2's average takes a while to drop
		}
		if it.Paused == (st.State == "paused") {
			f.pauseTries = 0
		}
		if st.Completed > 0 || st.Speed > 0 { // unknown until the download starts
			e.received(it, f, st.Completed)
			f.Completed = st.Completed
		}
		switch {
		case st.Missing || st.State == "removed":
			f.GID = "" // aria2 restarted: queue it again, it resumes
		case st.State == "complete":
			f.GID, f.speed, f.conns = "", 0, 0
			forget = append(forget, gid)
			e.fileComplete(it, f)
		case st.State == "error":
			f.GID, f.speed, f.conns = "", 0, 0
			forget = append(forget, gid)
			f.badLength = st.Total > 0 && st.Total != f.Size && f.Completed == 0 && !f.resumed
			if it.Source == Web {
				st.ErrorText = ""
			} // aria2 may quote the URL
			e.fileFailed(it, f, st.ErrorCode, st.ErrorText)
		case st.State != "paused":
			if it.Paused {
				pause = append(pause, r)
			}
			busy++
			pending += e.missingSpace(it, f)
		}
	}
	e.measure()
	// One publication at a time: moving to another volume copies the files.
	var finished *Item
	if !e.publishing {
		for _, it := range e.items {
			if it.StreamID != "" || it.Phase != Local || !it.canStart() || slices.ContainsFunc(it.Files, func(f *File) bool { return !f.Skip && !f.Done }) {
				continue
			}
			if finished == nil || byPriority(it, finished) < 0 {
				finished = it
			}
		}
		if finished != nil {
			finished.busy, e.publishing = true, true
		}
	}
	starts := e.nextFiles(set.MaxConcurrent+2-busy, pending)
	e.mu.Unlock()

	for _, r := range pause {
		e.mu.Lock()
		if e.items[r.it.Hash] == r.it && r.it.Paused && r.f.GID != "" {
			e.changePause(r)
		}
		e.mu.Unlock()
	}
	for _, gid := range forget {
		e.Aria.Forget(e.ctx, gid)
	}
	if finished != nil {
		e.wg.Go(func() {
			e.finalize(finished)
			e.mu.Lock()
			e.publishing = false
			e.mu.Unlock()
			kick(e.kickLocal)
		})
	}
	for _, r := range starts {
		e.start(r, set)
	}
	e.stopDownloads()
}

// A retry or a new file list must not lose an unconfirmed stop.
func (e *Engine) stopDownloads() {
	e.mu.Lock()
	stops := map[*Item][]string{}
	for _, it := range e.items {
		if len(it.Stopping) != 0 && it.Removing == nil {
			stops[it] = slices.Clone(it.Stopping)
		}
	}
	e.mu.Unlock()
	for it, gids := range stops {
		for _, gid := range gids {
			if err := e.Aria.Remove(e.ctx, gid); err != nil {
				slog.Warn("arrêt du téléchargement à reprendre", "err", err)
				continue
			}
			e.mu.Lock()
			if e.items[it.Hash] == it {
				it.Stopping = slices.DeleteFunc(it.Stopping, func(g string) bool { return g == gid })
				e.save(it)
			}
			e.mu.Unlock()
		}
	}
}

func (it *Item) canStart() bool {
	return !it.Paused && !it.busy && !it.Choosing && it.Removing == nil && len(it.Stopping) == 0
}

// nextFiles picks the files to queue, by item priority. aria2 only holds a few
// more files than it can download at once, so priorities keep their effect.
func (e *Engine) nextFiles(slots int, pending int64) []ref {
	if slots <= 0 {
		return nil
	}
	var items []*Item
	for _, it := range e.items {
		if it.StreamID == "" && (it.Phase == Remote || it.Phase == Local) && it.canStart() {
			items = append(items, it)
		}
	}
	slices.SortFunc(items, byPriority)
	free, _ := e.downloadSpace()
	now := time.Now()
	var out []ref
	for _, it := range items {
		b := e.seedbox(it.Account)
		// Queue the big files first: subtitles then fill the last slots.
		files := slices.Clone(it.Files)
		slices.SortStableFunc(files, func(a, b *File) int { return cmp.Compare(b.Size, a.Size) })
		for _, f := range files {
			if len(out) >= slots {
				return out
			}
			if !f.ready() || now.Before(f.next) {
				continue
			}
			if f.GID != "" && f.ariaState != "paused" || f.GID == "" && !f.empty && (f.url == "" || b == nil || now.Before(b.nextLink)) {
				continue
			}
			left := e.missingSpace(it, f)
			if left > 0 && free >= 0 && free-pending-diskReserve < left {
				e.diskFull(it)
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

func (e *Engine) downloadSpace() (free, total int64) {
	dir := filepath.Join(e.root, incompleteDir)
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		dir = e.root
	}
	return diskSpace(dir)
}

// missingSpace returns what a file will still take from the disk. aria2 may
// have reserved its full size already, whatever was downloaded.
func (e *Engine) missingSpace(it *Item, f *File) int64 {
	return max(0, f.Size-allocated(e.partPath(it, f)))
}

func (e *Engine) start(r ref, set Settings) {
	it, f := r.it, r.f
	it.diskMu.Lock()
	defer it.diskMu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.items[it.Hash] != it || !slices.Contains(it.Files, f) || !it.canStart() ||
		it.Phase != Local && it.Phase != Remote || !f.ready() {
		return
	}
	if f.GID != "" {
		if f.ariaState == "paused" {
			e.changePause(r)
		}
		return
	}
	b := e.seedbox(it.Account)
	if !f.empty && (b == nil || time.Now().Before(b.nextLink)) {
		return
	}
	err := e.checkPart(it)
	if os.IsNotExist(err) { // restored configuration without the downloads
		if err = e.reservePart(it); err == nil {
			err = e.save(it)
		}
	}
	remote := f.url
	var url string
	var linkErr error
	if err == nil {
		dir, ours, empty := e.partDir(it), f.SourceID == partial, f.empty
		var dl debrid.Client
		if !empty {
			dl = b.dl
		}
		e.mu.Unlock() // a slow disk must not block the interface
		if err = prepareFile(dir, f.Path, ours); err == nil && !empty {
			ctx, cancel := context.WithTimeout(e.ctx, 15*time.Second)
			url, linkErr = dl.Link(ctx, remote)
			cancel()
		}
		e.mu.Lock()
		if e.items[it.Hash] != it || !slices.Contains(it.Files, f) || !it.canStart() || f.url != remote {
			return
		}
	}
	if err != nil {
		it.setFailed(FailLocal, "préparation du fichier impossible : "+err.Error())
		e.save(it)
		slog.Error("fichier de téléchargement inaccessible", "err", err)
		return
	}
	if f.empty {
		f.SourceID = partial
		e.fileComplete(it, f)
		return
	}
	if it.Source == Web && url == it.Link {
		it.setFailed(FailRejected, "le débrideur n’a pas donné de lien direct")
		e.save(it)
		return
	}
	if linkErr != nil {
		e.linkFailed(b, it, f, linkErr)
		return
	}
	gid, path := RandomToken(8), e.partPath(it, f)
	f.GID, f.SourceID, f.ariaState, f.pauseTries = gid, partial, "", 0
	if err := e.save(it); err != nil {
		f.GID = ""
		it.setFailed(FailLocal, "sauvegarde du téléchargement impossible : "+err.Error())
		return
	}
	tuning := set.Tuning()
	if b.dl.ID() == "torbox" {
		// Avoid a full GET before the ranges. Some hosts refuse HEAD or give a wrong length.
		split := tuning.Connections > 1 && f.Size >= 2*(int64(tuning.MinSplitMB)<<20)
		tuning.UseHead = split && f.retries == 0 && !f.sizeRetried
		tuning.RemoveControl, f.badLength = f.badLength, false
	}
	e.mu.Unlock()
	err = e.Aria.Add(e.ctx, gid, url, filepath.Dir(path), filepath.Base(path), tuning)
	e.mu.Lock()
	if f.GID != gid {
		return // already scheduled to stop
	}
	switch {
	case aria2.Rejected(err):
		f.GID = ""
		e.fileFailed(it, f, "", "lien de téléchargement refusé par aria2")
	case err != nil:
		// The request may have succeeded. Check its GID on the next tick.
		f.next = time.Now().Add(5 * time.Second)
		slog.Warn("ajout aria2 à vérifier", "fichier", f.Path, "err", err)
	default:
		f.ariaState = "paused"
		if !it.Paused {
			e.changePause(r)
		}
	}
}

// linkFailed tells a file without a link from a service that gives none now.
func (e *Engine) linkFailed(b *seedbox, it *Item, f *File, err error) {
	switch debrid.Code(err) {
	case "infringingFile":
		e.remoteRejected(it, err.Error())
		e.save(it)
		return
	case "badId", "notAddTorrent":
		if f.retries >= maxRetries && e.tryAnother(it, err.Error()) {
			e.save(it)
			return
		}
		e.fileFailed(it, f, "", err.Error())
		return
	}
	wait := 30 * time.Second
	var de *debrid.Error
	if errors.As(err, &de) && !de.RetryAt.IsZero() {
		wait = time.Until(de.RetryAt)
	} else if debrid.Code(err) == "maxData" {
		wait = 30 * time.Minute
		if e.tryAnother(it, err.Error()) {
			e.limited(b, err)
			b.nextLink = time.Now().Add(wait)
			e.save(it)
			return
		}
	}
	b.nextLink = time.Now().Add(wait)
	it.notice = err.Error()
	slog.Warn("lien de téléchargement indisponible", "fichier", f.Path, "raison", err, "nouvel essai dans", wait.Round(time.Second))
}

// Called with mu held. Only tellStatus confirms the change.
func (e *Engine) changePause(r ref) {
	it, f := r.it, r.f
	gid, paused := f.GID, it.Paused
	action := e.Aria.Resume
	if paused {
		action = e.Aria.Pause
	}
	if f.pauseTries >= 3 && !paused {
		it.setFailed(FailLocal, "aria2 ne confirme pas la reprise du téléchargement")
		e.save(it)
		return
	}
	e.mu.Unlock()
	err := action(e.ctx, gid)
	e.mu.Lock()
	if f.GID != gid || it.Paused != paused {
		return
	}
	if err == nil && !paused {
		f.ariaState = "waiting"
	}
	if err == nil || aria2.Rejected(err) {
		f.pauseTries++
	} else {
		slog.Warn("commande aria2 à reprendre", "err", err)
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

func (e *Engine) refreshFile(it *Item, f *File, remote debrid.File) {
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

func (e *Engine) diskFull(it *Item) {
	it.notice = "espace disque insuffisant"
	e.tellOnce("disk", 20*time.Hour, AlertProblem, "Plus assez d’espace disque sur ton serveur, les téléchargements attendent")
}

// fileFailed schedules a new attempt with a fresh link.
func (e *Engine) fileFailed(it *Item, f *File, code, msg string) {
	if code == "9" { // disk full
		e.diskFull(it)
		f.next = time.Now().Add(time.Minute)
		return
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
		return
	}
	it.setFailed(FailLocal, fmt.Sprintf("%s : %s", f.Path, msg))
	e.save(it)
}

var errPaused = errors.New("publication en pause")

// finalize publishes a complete inventory with one rename.
func (e *Engine) finalize(it *Item) {
	it.diskMu.Lock()
	defer it.diskMu.Unlock()
	e.mu.Lock()
	if e.items[it.Hash] != it || it.Phase != Local || it.Paused {
		it.busy = false
		e.mu.Unlock()
		return
	}
	err := e.publish(it)
	if e.items[it.Hash] != it || it.Removing != nil {
		e.mu.Unlock()
		return
	}
	it.busy = false
	if err != nil {
		if cleanErr := e.cleanStage(it); cleanErr != nil {
			slog.Warn("copie interrompue conservée", "err", cleanErr)
		}
		if err != errPaused {
			it.setFailed(FailLocal, "publication impossible : "+err.Error())
			slog.Error("publication impossible", "nom", it.Name, "err", err)
		}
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
	e.countFinished(it)
	total, _ := it.size()
	if it.StreamID != "" {
		slog.Info("streaming prêt", "nom", it.Name)
	} else {
		slog.Info("téléchargement terminé", "nom", it.Name, "dossier", filepath.Join(it.SavePath, it.Folder), "vitesse moyenne", rate(total, it.DoneAt.Sub(it.LocalStartAt)))
	}
	e.tellStep(AlertFinished, it)
	kick(e.kickArr)
	e.mu.Unlock()

	if err := syncDir(it.SavePath); err != nil {
		slog.Warn("synchronisation impossible, source conservée", "err", err)
		return
	}
	if err := e.cleanPart(it, true); err != nil {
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
	original := e.folderName(it)
	name := original
	for n := 1; ; n++ {
		_, err := os.Lstat(filepath.Join(base, name))
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if os.IsNotExist(err) && !e.reserved(it, base, name) {
			break
		}
		name = fmt.Sprintf("%s [%s]", original, it.Hash[:8])
		if n > 1 {
			name = fmt.Sprintf("%s [%s-%d]", original, it.Hash[:8], n)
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

	if it.StreamID != "" {
		return e.publishStream(it, tmp, filepath.Join(base, name))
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
			if it.Paused {
				return errPaused
			}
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
	if it.Paused {
		return errPaused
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
