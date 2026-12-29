package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

func (s Settings) streamBase() string {
	return strings.TrimRight(cmp.Or(s.StreamURL, s.PublicURL), "/")
}

func (it *Item) setStreaming(set Settings, override *bool) error {
	app, _ := set.InstanceFor(it.Category)
	if it.Source != "" || override != nil && !*override || override == nil && !app.Streaming {
		it.Plex = false
		return nil
	}
	if !app.CanStream() {
		return errors.New("choisis une catégorie Radarr, Sonarr ou Whisparr pour le streaming")
	}
	if override == nil {
		it.Plex = app.Plex
	}
	if !it.Plex {
		u, err := url.Parse(set.streamBase())
		if err != nil || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return errors.New("renseigne l’adresse de Conveyarr pour Jellyfin ou Emby dans les réglages")
		}
	}
	it.StreamID = RandomToken(16)
	return nil
}

func (it *Item) streamVideo(f *File) bool {
	return it.StreamID != "" && videoExt[strings.ToLower(path.Ext(f.Path))] != ""
}

// The original size is still needed for playback and a later local download.
func (f *File) output() *File {
	if f.Strm == "" {
		return f
	}
	return &File{Path: f.Strm, Size: f.StrmSize, Done: f.Done, FinalID: f.FinalID, Percent: f.Percent}
}

func (e *Engine) publishStreams() {
	e.mu.Lock()
	defer e.mu.Unlock()
	var next *Item
	for _, it := range e.items {
		if it.StreamID != "" && it.Phase == Local && it.canStart() && !time.Now().Before(it.nextTry) && !it.needsURL() && (next == nil || byPriority(it, next) < 0) {
			next = it
		}
	}
	if next != nil {
		next.busy = true
		e.wg.Go(func() { e.finalize(next) })
	}
}

// The same hidden directory and final rename as a download, with an independent
// manifest. Save the names before creating files and the registry before rename.
func (e *Engine) publishStream(it *Item, tmp, dst string) error {
	set := e.Config.Get()
	app, _ := set.InstanceFor(it.Category)
	b := e.seedbox(it.Account)
	if b == nil || !app.CanStream() || !it.Plex && set.streamBase() == "" {
		return errors.New("vérifie l’application et le compte de streaming")
	}
	s := &stream{Folder: it.Folder, ID: it.StreamID, Name: it.Name, Category: it.Category, AppID: app.ID, Hash: it.Hash, Magnet: it.Magnet, Account: it.Account, Provider: b.dl.ID(), RemoteID: it.RemoteID, Created: time.Now()}
	used := map[string]bool{}
	for _, f := range it.Files {
		if !f.Skip && !it.streamVideo(f) {
			if strings.EqualFold(path.Ext(f.Path), ".strm") {
				return errors.New("ce torrent contient déjà un fichier .strm")
			}
			used[fold(f.Path)] = true
		}
	}
	addresses := map[*File]string{}
	for _, f := range it.Files {
		if f.Skip || !it.streamVideo(f) {
			continue
		}
		if f.Size <= 0 {
			return errors.New("taille vidéo inconnue")
		}
		if it.Plex {
			i := len(s.Files)
			s.Files = append(s.Files, streamFile{Path: f.Path, Size: f.Size})
			if set.WebDAVMount != "" {
				f.Link = filepath.Join(set.WebDAVMount, s.ID, s.davName(i))
			}
			continue
		}
		base := strings.TrimSuffix(f.Path, path.Ext(f.Path))
		f.Strm = base + ".strm"
		for n := 2; used[fold(f.Strm)]; n++ {
			f.Strm = fmt.Sprintf("%s (%d).strm", base, n)
		}
		used[fold(f.Strm)] = true
		s.Files = append(s.Files, streamFile{Path: f.Path, Strm: f.Strm, Size: f.Size})
		addresses[f] = set.streamBase() + e.streamPath(s, len(s.Files)-1) + "\n"
		f.StrmSize = int64(len(addresses[f]))
	}
	if len(s.Files) == 0 {
		return errors.New("aucune vidéo sélectionnée pour le streaming")
	}
	dl, plan := b.dl, slices.Clone(it.Files)
	if it.Plex {
		if err := e.checkMount(it, s, set, plan); err != nil {
			return err
		}
	}
	if err := e.save(it); err != nil {
		return err
	}
	sidecars := false
	for _, f := range plan {
		if f.Skip {
			continue
		}
		if f.Link != "" {
			if err := stageLink(tmp, f); err != nil {
				return err
			}
			f.FinalID, f.Done = ownStamp(tmp, f), true
			continue
		}
		sidecars = true
		out := *f.output()
		remote := f.url
		e.mu.Unlock()
		it.diskMu.Unlock()
		err := writeStreamFile(e.ctx, dl, tmp, out.Path, out.Size, addresses[f], remote)
		it.diskMu.Lock()
		e.mu.Lock()
		if e.items[it.Hash] != it || it.Removing != nil {
			return errPaused
		}
		if err != nil {
			return err
		}
		if it.Paused || e.ctx.Err() != nil {
			return errPaused
		}
		if !slices.Equal(it.Files, plan) || it.Phase != Local || it.Category != s.Category || it.Account != s.Account {
			return errors.New("transfert modifié pendant la publication")
		}
		f.FinalID, f.Done = ownStamp(tmp, &out), true
	}
	if it.Plex && sidecars {
		if err := e.checkMount(it, s, set, plan); err != nil {
			return err
		}
	}
	for _, f := range plan {
		if !f.Skip && (f.FinalID == "" || !f.matchesOutput(tmp)) {
			return fmt.Errorf("copie incomplète : %s", f.output().Path)
		}
	}
	if err := e.save(it); err != nil {
		return err
	}
	if err := e.saveStream(s); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		if e.db.DeleteStream(s.ID) == nil {
			delete(e.streams, s.ID)
		}
		return err
	}
	return nil
}

func writeStreamFile(ctx context.Context, dl debrid.Client, dir, name string, size int64, address, remote string) error {
	var src io.Reader = strings.NewReader(address)
	if address == "" && size > 0 {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		failed := fmt.Errorf("téléchargement de %s impossible", name)
		link, err := dl.Link(ctx, remote)
		if err != nil {
			return failed
		}
		req, err := http.NewRequestWithContext(ctx, "GET", link, nil)
		if err != nil {
			return failed
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return failed
		}
		defer res.Body.Close()
		if res.StatusCode != 200 || strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") {
			return failed
		}
		src = io.LimitReader(res.Body, size+1)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.MkdirAll(filepath.Dir(name), 0o777); err != nil {
		return err
	}
	out, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o666)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, src)
	if errors.Join(err, out.Sync(), out.Close()) != nil || n != size {
		return fmt.Errorf("fichier incomplet : %s", name)
	}
	return nil
}
