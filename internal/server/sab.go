package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/ItsMariusBC/Conveyarr/internal/engine"
)

// SABnzbd's clients send the key in the query, even for multipart uploads.
func (s *Server) sab(w http.ResponseWriter, r *http.Request) {
	set := s.Engine.Config.Get()
	if !set.UsenetEnabled() {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	attempt := s.reserve(loginClient{ip: s.visitor(r), sab: true})
	if attempt == nil {
		fail(w, http.StatusTooManyRequests, "trop de tentatives, réessaie dans cinq minutes")
		return
	}
	if set.SABKey == "" || !same(q.Get("apikey"), set.SABKey) {
		fail(w, http.StatusForbidden, "clé API incorrecte")
		return
	}
	s.mu.Lock()
	attempt.n--
	s.mu.Unlock()
	var err error
	var out any = map[string]bool{"status": true}
	mode := q.Get("mode")
	switch mode {
	case "version":
		out = map[string]string{"version": "4.5.0"}
	case "get_config":
		cats := []map[string]string{{"name": "*", "dir": ""}}
		for _, cat := range s.Engine.Categories() {
			cats = append(cats, map[string]string{"name": cat, "dir": filepath.Base(s.Engine.CategoryPath(cat))})
		}
		out = map[string]any{"config": map[string]any{
			"misc":       map[string]any{"complete_dir": s.Engine.Root(), "history_retention_option": "all", "pre_check": false},
			"categories": cats, "servers": []any{}, "sorters": []any{},
		}}
	case "fullstatus":
		out = map[string]any{"status": map[string]string{"completedir": s.Engine.Root()}}
	case "addfile", "addurl":
		cat := q.Get("cat")
		if cat == "*" {
			cat = ""
		}
		req := engine.AddRequest{Automatic: true, Category: cat, Paused: q.Get("priority") == "-2"}
		if mode == "addurl" {
			req.File, req.NZB, err = fetchNZB(r.Context(), q.Get("name"), q.Get("nzbname"))
		} else {
			file, h, openErr := r.FormFile("name")
			if openErr != nil {
				err = errors.New("fichier NZB manquant")
			} else {
				defer file.Close()
				req.NZB = cmp.Or(q.Get("nzbname"), h.Filename)
				req.File, err = readNZB(file)
			}
		}
		if err == nil {
			var hash string
			hash, err = s.Engine.Add(req)
			out = map[string]any{"status": true, "nzo_ids": []string{strings.ToUpper(hash)}}
		}
	case "queue", "history", "retry":
		if mode != "retry" && q.Get("name") == "" {
			out = s.sabList(r, mode)
			break
		}
		id := q.Get("value")
		v, ok := s.Engine.Item(id)
		switch {
		case !ok || v.Source != engine.Usenet:
			err = errors.New("téléchargement Usenet inconnu")
		case mode == "retry" && v.Phase == engine.Failed:
			err = s.Engine.Retry(id)
			out = map[string]any{"status": true, "nzo_id": strings.ToUpper(id)}
		case mode != "retry" && q.Get("name") == "delete" && (mode == "history") == inHistory(v):
			err = s.Engine.Delete(id, q.Get("del_files") == "1")
		default:
			err = errors.New("commande indisponible pour ce téléchargement")
		}
	default:
		err = errors.New("commande SABnzbd inconnue")
	}
	if err != nil {
		out = map[string]any{"status": false, "error": err.Error()}
	}
	writeJSON(w, http.StatusOK, out)
}

func inHistory(v engine.View) bool { return v.Phase == engine.Done || v.Phase == engine.Failed }

func (s *Server) sabList(r *http.Request, mode string) map[string]any {
	q := r.URL.Query()
	history := mode == "history"
	items := slices.DeleteFunc(s.Engine.Summaries(), func(v engine.View) bool {
		return v.Source != engine.Usenet || inHistory(v) != history || q.Get("category") != "" && q.Get("category") != cmp.Or(v.Category, "*")
	})
	if history {
		slices.SortStableFunc(items, func(a, b engine.View) int { return cmp.Compare(max(b.DoneAt, b.AddedAt), max(a.DoneAt, a.AddedAt)) })
	}
	total := len(items)
	start, _ := strconv.Atoi(q.Get("start"))
	items = items[min(total, max(0, start)):]
	if n, _ := strconv.Atoi(q.Get("limit")); n > 0 {
		items = items[:min(len(items), n)]
	}
	slots := make([]map[string]any, 0, len(items))
	for i, v := range items {
		cat, id := cmp.Or(v.Category, "*"), strings.ToUpper(v.Hash)
		if history {
			status, storage := "Completed", v.ContentPath
			if v.Phase == engine.Failed {
				status, storage = "Failed", ""
			}
			slots = append(slots, map[string]any{"nzo_id": id, "name": v.Name, "nzb_name": v.Name + ".nzb", "category": cat,
				"status": status, "storage": storage, "bytes": v.Size, "fail_message": v.Error, "download_time": max(0, v.DoneAt-v.AddedAt)})
			continue
		}
		status := "Downloading"
		if v.Paused || v.Choosing {
			status = "Paused"
		} else if v.Phase == engine.Pending || v.RemoteWait == "en file" {
			status = "Queued"
		}
		mb, seconds := float64(v.Size)/(1<<20), max(0, v.ETA)
		slots = append(slots, map[string]any{"nzo_id": id, "filename": v.Name, "cat": cat, "index": start + i, "status": status, "priority": "Normal",
			"mb": mb, "mbleft": mb * (1 - v.Progress), "percentage": int(100 * v.Progress), "timeleft": fmt.Sprintf("%d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60)})
	}
	return map[string]any{mode: map[string]any{"paused": false, "slots": slots, "noofslots": total}}
}

func readNZB(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxTorrent+1))
	if err != nil {
		return nil, errors.New("lecture du fichier NZB impossible")
	}
	if len(data) > maxTorrent {
		return nil, errors.New("fichier NZB trop volumineux")
	}
	return data, nil
}

// Fetch private indexer links here. Only the NZB goes to TorBox.
func fetchNZB(ctx context.Context, link, name string) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", link, nil)
	if err != nil || req.URL.Scheme != "http" && req.URL.Scheme != "https" {
		return nil, "", errors.New("adresse du fichier NZB invalide")
	}
	res, err := fetcher.Do(req)
	if err != nil {
		return nil, "", errors.New("téléchargement du fichier NZB impossible")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("téléchargement du fichier NZB impossible (HTTP %d)", res.StatusCode)
	}
	_, params, _ := mime.ParseMediaType(res.Header.Get("Content-Disposition"))
	data, err := readNZB(res.Body)
	return data, cmp.Or(name, params["filename"], "Téléchargement Usenet"), err
}
