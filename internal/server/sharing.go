package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"strings"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
	"github.com/ItsMariusBC/Conveyarr/internal/engine"
)

func (s *Server) sharingRoutes(private func(string, http.HandlerFunc)) {
	private("GET /api/seedbox", func(w http.ResponseWriter, r *http.Request) {
		torrents, services := s.Engine.Shared(r.Context())
		writeJSON(w, 200, map[string]any{"torrents": torrents, "services": services})
	})
	private("GET /api/seedbox/cleanup", func(w http.ResponseWriter, r *http.Request) {
		preview, err := s.Engine.PreviewCleanup(r.Context())
		s.reply(w, err, preview)
	})
	private("POST /api/seedbox/cleanup", func(w http.ResponseWriter, r *http.Request) {
		in, ok := decode[struct {
			ID        string `json:"id"`
			Selection []int  `json:"selection"`
			Confirm   bool   `json:"confirm"`
		}](w, r)
		if !ok {
			return
		}
		if !in.Confirm {
			fail(w, http.StatusBadRequest, "confirme le retrait des torrents choisis")
			return
		}
		n, err := s.Engine.ConfirmCleanup(r.Context(), in.ID, in.Selection)
		if err != nil && n > 0 {
			writeJSON(w, 200, map[string]any{"ok": true, "done": n, "error": err.Error()})
			return
		}
		s.reply(w, err, map[string]any{"ok": true, "done": n})
	})
	private("POST /api/seedbox/{action}", s.apiSharedAction)
	private("GET /api/seedbox/{provider}/{hash}/files", func(w http.ResponseWriter, r *http.Request) {
		files, err := s.Engine.SharedFiles(r.Context(), pathTarget(r))
		s.reply(w, err, files)
	})
	private("GET /api/seedbox/{provider}/{hash}/torrent", func(w http.ResponseWriter, r *http.Request) {
		name, file, err := s.Engine.ExportShared(r.Context(), pathTarget(r))
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/x-bittorrent")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		w.Write(file)
	})
	private("POST /api/seedbox/{provider}/{hash}/link", func(w http.ResponseWriter, r *http.Request) {
		in, ok := decode[struct {
			File string `json:"file"` // every file in a ZIP without it
		}](w, r)
		if !ok {
			return
		}
		link, err := s.Engine.SharedLink(r.Context(), pathTarget(r), in.File)
		s.reply(w, err, map[string]any{"ok": true, "url": link})
	})
	private("POST /api/items/{hash}/files", func(w http.ResponseWriter, r *http.Request) {
		in, ok := decode[struct {
			Wanted []string `json:"wanted"`
		}](w, r)
		if ok {
			s.reply(w, s.Engine.ChooseFiles(context.WithoutCancel(r.Context()), r.PathValue("hash"), in.Wanted), map[string]bool{"ok": true})
		}
	})
}

func pathTarget(r *http.Request) engine.Target {
	target := engine.Target{Provider: r.PathValue("provider"), Hash: r.PathValue("hash")}
	if id, ok := strings.CutPrefix(target.Hash, "id:"); ok {
		target.ID, target.Hash = id, ""
	}
	return target
}

// apiSharedAction applies one action to several torrents. It fails only if none
// of them could change.
func (s *Server) apiSharedAction(w http.ResponseWriter, r *http.Request) {
	in, ok := decode[struct {
		Targets  []engine.Target `json:"targets"`
		Plan     engine.Plan     `json:"plan"`
		Edit     debrid.Edit     `json:"edit"`
		Unwanted []string        `json:"unwanted"`
		Category string          `json:"category"`
	}](w, r)
	if !ok {
		return
	}
	if len(in.Targets) == 0 || len(in.Targets) > 1000 {
		fail(w, http.StatusBadRequest, "aucun torrent choisi")
		return
	}
	ctx := context.WithoutCancel(r.Context()) // a closed page does not stop halfway
	var errs []error
	switch action := r.PathValue("action"); action {
	case "remove":
		errs = s.Engine.RemoveShared(ctx, in.Targets)
	case "plan":
		errs = s.Engine.SetPlan(ctx, in.Targets, in.Plan)
	case "edit":
		if err := checkEdit(&in.Edit, len(in.Targets)); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		errs = s.Engine.EditShared(ctx, in.Targets, in.Edit)
	case "choose":
		for _, target := range in.Targets {
			errs = append(errs, s.Engine.ChooseShared(ctx, target, in.Unwanted))
		}
	case "fetch":
		errs = s.Engine.Fetch(ctx, in.Targets, in.Category)
	case debrid.Reannounce, debrid.Resume, debrid.Start, debrid.Stop:
		errs = s.Engine.DoShared(ctx, in.Targets, action)
	default:
		fail(w, http.StatusNotFound, "action inconnue")
		return
	}
	failed := 0
	var first error
	for _, err := range errs {
		if err != nil {
			failed++
			first = cmp.Or(first, err)
		}
	}
	if failed == len(errs) {
		fail(w, http.StatusBadRequest, first.Error())
		return
	}
	out := map[string]any{"ok": true, "done": len(errs) - failed, "failed": failed}
	if first != nil {
		out["error"] = first.Error()
	}
	writeJSON(w, 200, out)
}

// checkEdit follows the rules of TorBox.
func checkEdit(e *debrid.Edit, targets int) error {
	valid := func(s string) bool { return len([]rune(s)) > 1 && len([]rune(s)) < 200 }
	if e.Name != nil {
		*e.Name = strings.TrimSpace(*e.Name)
		if targets > 1 {
			return errors.New("renomme un seul torrent à la fois")
		}
		if !valid(*e.Name) {
			return errors.New("le nom doit compter entre 2 et 199 caractères")
		}
	}
	if e.Tags != nil {
		tags := []string{}
		for _, tag := range *e.Tags {
			if tag = strings.TrimSpace(tag); tag == "" {
				continue
			}
			if !valid(tag) {
				return errors.New("chaque étiquette doit compter entre 2 et 199 caractères")
			}
			tags = append(tags, tag)
		}
		e.Tags = &tags
	}
	if *e == (debrid.Edit{}) {
		return errors.New("aucun changement")
	}
	return nil
}

// addOptions reads what the user chose for one addition.
func addOptions(r *http.Request, req *engine.AddRequest) error {
	if raw := r.FormValue("streaming"); raw != "" {
		if raw != "true" && raw != "false" {
			return errors.New("choix de lecture invalide")
		}
		v := raw == "true"
		req.Streaming = &v
		req.Plex = v && r.FormValue("plex") == "true"
	}
	req.Provider, req.Choose = r.FormValue("provider"), r.FormValue("choose") == "1"
	if raw := r.FormValue("plan"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &req.Plan); err != nil {
			return errors.New("fin de partage illisible")
		}
	}
	return req.Plan.Check()
}
