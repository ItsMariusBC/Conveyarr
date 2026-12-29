package server

import (
	"cmp"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/engine"
)

// Conveyarr presents itself as qBittorrent 4.6. Every Radarr, Sonarr and
// Prowlarr version understands its "pausedUP" state, while older ones do not
// know the "stoppedUP" of qBittorrent 5.
const (
	qbitVersion = "v4.6.7"
	qbitAPI     = "2.9.3"
	noETA       = 8640000 // qBittorrent's "infinite"
)

// NZBs belong to the SABnzbd client. Only the manual import may replace a
// shortcut: keep the local copy out of automatic imports and callbacks for the
// original download.
func qbitHidden(v engine.View) bool { return v.Source == engine.Usenet || v.Keeping }

func (s *Server) qbitList() []engine.View { return slices.DeleteFunc(s.Engine.List(), qbitHidden) }

func (s *Server) qbitRoutes(mux *http.ServeMux) {
	text := func(body string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			io.WriteString(w, body)
		}
	}
	register := func(path string, h http.HandlerFunc, read bool, required ...string) {
		mux.HandleFunc("/api/v2/"+path, func(w http.ResponseWriter, r *http.Request) {
			if !s.qbitAllowed(r) {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
			if r.Method != http.MethodPost && !(read && r.Method == http.MethodGet) {
				allow := "POST"
				if read {
					allow = "GET, POST"
				}
				w.Header().Set("Allow", allow)
				http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
				return
			}
			err := r.ParseForm()
			if err == nil && strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
				err = r.ParseMultipartForm(maxTorrent)
			}
			if err != nil {
				http.Error(w, "Bad Request", http.StatusBadRequest)
				return
			}
			for _, key := range required {
				empty := strings.Trim(r.FormValue(key), "| ") == ""
				if !r.Form.Has(key) || empty && (key == "hashes" || key == "categories") {
					http.Error(w, "Missing parameter: "+key, http.StatusBadRequest)
					return
				}
			}
			h(w, r)
		})
	}
	handle := func(path string, h http.HandlerFunc) { register(path, h, true) }
	post := func(path string, h http.HandlerFunc, required ...string) { register(path, h, false, required...) }
	unsupported := func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "Commande non prise en charge par Conveyarr", http.StatusNotImplemented)
	}

	mux.HandleFunc("POST /api/v2/auth/login", s.qbitLogin)
	mux.HandleFunc("/api/v2/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		s.logout(w, r, qbitCookie, "qbit")
	})
	handle("app/version", text(qbitVersion))
	handle("app/webapiVersion", text(qbitAPI))
	handle("app/buildInfo", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]int{"bitness": strconv.IntSize})
	})
	handle("app/defaultSavePath", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, s.Engine.Root()) })
	handle("app/preferences", s.qbitPreferences)
	post("app/setPreferences", unsupported)

	handle("transfer/info", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, s.qbitTransfer(s.qbitList(), s.Engine.Status()))
	})
	handle("transfer/speedLimitsMode", text("0"))
	handle("transfer/downloadLimit", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, strconv.FormatInt(s.Engine.Config.Get().Tuning().LimitBytes(), 10))
	})
	handle("transfer/uploadLimit", text("0"))

	var rid atomic.Uint32
	handle("sync/maindata", func(w http.ResponseWriter, r *http.Request) {
		list := s.qbitList()
		torrents := map[string]any{}
		for i, v := range list {
			t := qbitTorrent(v)
			t["priority"] = i + 1
			torrents[v.Hash] = t
		}
		status := s.Engine.Status()
		state := s.qbitTransfer(list, status)
		state["free_space_on_disk"] = status.DiskFree
		state["queueing"] = true
		writeJSON(w, 200, map[string]any{
			"rid": (rid.Add(1)-1)%1_000_000 + 1, "full_update": true, "torrents": torrents, "categories": s.qbitCategories(), "tags": qbitTags(list), "server_state": state,
		})
	})

	handle("torrents/info", s.qbitInfo)
	handle("torrents/count", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, strconv.Itoa(len(s.qbitList()))) })
	handle("torrents/properties", s.qbitProperties)
	handle("torrents/files", s.qbitFiles)
	handle("torrents/trackers", s.qbitEmptyFor)
	handle("torrents/webseeds", s.qbitEmptyFor)
	post("torrents/add", s.qbitAdd)
	handle("torrents/categories", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, s.qbitCategories()) })
	post("torrents/createCategory", func(w http.ResponseWriter, r *http.Request) {
		name := r.FormValue("category")
		if name == "" {
			http.Error(w, "Category name is empty", http.StatusBadRequest)
			return
		}
		if r.FormValue("savePath") != "" || r.FormValue("downloadPath") != "" || qbitBool(r.FormValue("downloadPathEnabled")) {
			http.Error(w, "Conveyarr choisit le dossier de chaque catégorie", http.StatusConflict)
			return
		}
		if slices.Contains(s.Engine.Categories(), name) {
			http.Error(w, "Cette catégorie existe déjà", http.StatusConflict)
			return
		}
		if err := s.Engine.AddCategory(name); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
		}
	})
	post("torrents/editCategory", unsupported)
	post("torrents/removeCategories", func(w http.ResponseWriter, r *http.Request) {
		if err := s.Engine.RemoveCategories(strings.Split(r.FormValue("categories"), "\n")); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
		}
	}, "categories")
	handle("torrents/tags", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, qbitTags(s.qbitList())) })

	each := func(fn func(r *http.Request, hash string) error) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var failed error
			for _, h := range s.hashes(r.FormValue("hashes")) {
				if v, ok := s.Engine.Item(h); ok && qbitHidden(v) {
					continue
				}
				if err := fn(r, h); err != nil && !errors.Is(err, engine.ErrNotFound) {
					failed = err
				}
			}
			if failed != nil {
				http.Error(w, failed.Error(), http.StatusConflict)
			}
		}
	}
	pause := each(func(_ *http.Request, h string) error { return s.Engine.SetPaused(h, true) })
	resume := each(func(_ *http.Request, h string) error { return s.Engine.SetPaused(h, false) })
	post("torrents/pause", pause, "hashes")
	post("torrents/stop", pause, "hashes")
	post("torrents/resume", resume, "hashes")
	post("torrents/start", resume, "hashes")
	// The apps send these after adding a torrent. Force start still resumes it.
	post("torrents/setForceStart", resume, "hashes", "value")
	post("torrents/setShareLimits", text(""), "hashes")
	post("torrents/delete", each(func(r *http.Request, h string) error {
		// The apps omit deleteFiles when keeping the data.
		return s.Engine.Delete(h, qbitBool(r.FormValue("deleteFiles")))
	}), "hashes")
	post("torrents/setCategory", each(func(r *http.Request, h string) error {
		return s.Engine.SetCategory(h, r.FormValue("category"))
	}), "hashes", "category")
	post("torrents/addTags", each(func(r *http.Request, h string) error {
		return s.Engine.SetTags(h, splitList(r.FormValue("tags")), true)
	}), "hashes", "tags")
	post("torrents/removeTags", each(func(r *http.Request, h string) error {
		return s.Engine.SetTags(h, splitList(r.FormValue("tags")), false)
	}), "hashes")
	post("torrents/topPrio", each(func(_ *http.Request, h string) error { return s.Engine.SetPriority(h, true) }), "hashes")
	post("torrents/bottomPrio", each(func(_ *http.Request, h string) error { return s.Engine.SetPriority(h, false) }), "hashes")
	for _, p := range []string{"increasePrio", "decreasePrio", "recheck", "setLocation", "setAutoManagement", "setSuperSeeding", "reannounce", "createTags",
		"deleteTags", "toggleSequentialDownload", "toggleFirstLastPiecePrio", "filePrio", "setDownloadLimit", "setUploadLimit"} {
		post("torrents/"+p, unsupported)
	}
}

func qbitBool(value string) bool { return strings.EqualFold(value, "true") }

func splitList(v string) []string {
	var out []string
	for _, t := range strings.Split(v, ",") {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func (s *Server) qbitAllowed(r *http.Request) bool {
	set := s.Engine.Config.Get()
	if key, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); found {
		return same(key, set.ClientPass)
	}
	return hasSession(r, set, qbitCookie, "qbit")
}

func (s *Server) qbitLogin(w http.ResponseWriter, r *http.Request) {
	err := r.ParseForm()
	if err == nil && strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		err = r.ParseMultipartForm(maxRequest)
	}
	if err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			http.Error(w, "Request too large", http.StatusRequestEntityTooLarge)
		} else {
			http.Error(w, "Bad Request", http.StatusBadRequest)
		}
		return
	}
	set := s.Engine.Config.Get()
	good, limited := s.login(r, set, r.FormValue("username"), r.FormValue("password"), true)
	if limited {
		http.Error(w, "User's IP is banned for too many failed login attempts", http.StatusForbidden)
		return
	}
	if !good {
		io.WriteString(w, "Fails.")
		return
	}
	setSession(w, r, set.SessionSecret, qbitCookie, "qbit", http.SameSiteStrictMode)
	io.WriteString(w, "Ok.")
}

func (s *Server) qbitPreferences(w http.ResponseWriter, r *http.Request) {
	set := s.Engine.Config.Get()
	writeJSON(w, 200, map[string]any{
		"save_path": s.Engine.Root(), "temp_path": s.Engine.Root(), "temp_path_enabled": false, "locale": "fr",
		"dht": true, "pex": true, "lsd": true, "listen_port": 6881,
		"queueing_enabled": true, "max_active_downloads": set.MaxConcurrent, "max_active_torrents": -1, "max_active_uploads": -1,
		"max_ratio_enabled": false, "max_ratio": -1, "max_ratio_act": 0,
		"max_seeding_time_enabled": false, "max_seeding_time": -1,
		"max_inactive_seeding_time_enabled": false, "max_inactive_seeding_time": -1,
		"dl_limit": set.Tuning().LimitBytes(), "up_limit": 0, "auto_tmm_enabled": false, "create_subfolder_enabled": true, "start_paused_enabled": false,
	})
}

func (s *Server) qbitTransfer(list []engine.View, status engine.Status) map[string]any {
	set := s.Engine.Config.Get()
	connection := "connected"
	down := !slices.ContainsFunc(status.Debrids, func(d engine.DebridStatus) bool { return d.Error == "" })
	if !status.AriaReady || down || set.DebridKey == "" {
		connection = "disconnected"
	}
	var speed, done int64
	for _, v := range list {
		speed += v.Speed
		done += v.Completed
	}
	return map[string]any{
		"connection_status": connection, "dht_nodes": 0, "dl_info_speed": speed, "dl_info_data": done,
		"dl_rate_limit": set.Tuning().LimitBytes(), "up_info_speed": 0, "up_info_data": 0, "up_rate_limit": 0,
	}
}

func (s *Server) qbitCategories() map[string]any {
	out := map[string]any{}
	for _, c := range s.Engine.Categories() {
		out[c] = map[string]string{"name": c, "savePath": s.Engine.CategoryPath(c)}
	}
	return out
}

func qbitTags(list []engine.View) []string {
	out := []string{}
	for _, v := range list {
		for _, t := range v.Tags {
			if !slices.Contains(out, t) {
				out = append(out, t)
			}
		}
	}
	return out
}

func (s *Server) hashes(v string) []string {
	if v == "all" {
		var out []string
		for _, it := range s.qbitList() {
			out = append(out, it.Hash)
		}
		return out
	}
	hashes := strings.FieldsFunc(v, func(c rune) bool { return c == '|' })
	for i, hash := range hashes {
		hashes[i] = s.Engine.ResolveHash(hash)
	}
	return hashes
}

// qbitState maps an item to the qBittorrent state with the same meaning for
// Radarr and Sonarr.
func qbitState(v engine.View) string {
	switch {
	case v.Phase == engine.Done:
		return "pausedUP"
	case v.Phase == engine.Failed:
		return "error"
	case v.Paused:
		return "pausedDL"
	case v.Phase == engine.Pending:
		return "queuedDL"
	case v.Stalled:
		return "stalledDL"
	case v.Phase == engine.Remote && len(v.Files) == 0:
		return "metaDL"
	default:
		return "downloading"
	}
}

func magnetURI(hash string) string {
	if len(hash) == 64 {
		return "magnet:?xt=urn:btmh:1220" + hash
	}
	return "magnet:?xt=urn:btih:" + hash
}

// The apps derive remaining bytes from progress. Count only local bytes.
func qbitProgress(size, completed int64, done bool) float64 {
	if done {
		return 1
	}
	if size <= 0 {
		return 0
	}
	return float64(completed) / float64(size)
}

func qbitTorrent(v engine.View) map[string]any {
	total := v.Size
	for _, f := range v.Files {
		if f.Skip {
			total += f.Size
		}
	}
	eta := v.ETA
	if v.Speed == 0 || eta < 0 || eta > noETA || v.Phase == engine.Done {
		eta = noETA
	}
	doneAt := v.DoneAt
	if doneAt == 0 {
		doneAt = -1
	}
	activity := doneAt
	if v.Speed > 0 {
		activity = time.Now().Unix()
	}
	state := qbitState(v)
	v1, v2, magnet := v.Hash, v.HashV2, magnetURI(v.Hash)
	if len(v.Hash) == 64 {
		v1, v2 = "", v.Hash
	} else if v2 != "" {
		magnet += "&xt=urn:btmh:1220" + v2
	}
	return map[string]any{
		"hash": v.Hash, "infohash_v1": v1, "infohash_v2": v2, "name": v.Name, "size": v.Size, "total_size": total,
		"progress": qbitProgress(v.Size, v.Completed, v.Phase == engine.Done), "dlspeed": v.Speed, "upspeed": 0, "eta": eta, "state": state,
		"category": v.Category, "tags": strings.Join(v.Tags, ", "),
		"save_path": v.SavePath, "content_path": v.ContentPath, "root_path": v.ContentPath, "download_path": "",
		"added_on": v.AddedAt, "completion_on": doneAt, "last_activity": activity,
		"amount_left": max(0, v.Size-v.Completed), "completed": v.Completed, "downloaded": v.Completed,
		"uploaded": 0, "num_seeds": -1, "num_complete": -1, "num_leechs": -1, "num_incomplete": -1,
		// The seeding goal is always reached: Radarr/Sonarr may move the files
		// and delete the download as soon as they have imported it.
		"ratio": 1, "ratio_limit": 0, "max_ratio": 0, "seeding_time": 0, "seeding_time_limit": -2, "max_seeding_time": -1,
		"inactive_seeding_time_limit": -2, "max_inactive_seeding_time": -1,
		"availability": -1, "auto_tmm": false, "force_start": false, "seq_dl": false, "f_l_piece_prio": false, "super_seeding": false,
		"dl_limit": 0, "up_limit": 0, "magnet_uri": magnet, "tracker": "", "trackers_count": 0,
	}
}

func matchFilter(filter, state string) bool {
	up := state == "pausedUP"
	active := state == "downloading" || state == "metaDL"
	switch filter {
	case "", "all":
		return true
	case "completed":
		return up
	case "downloading":
		return !up && state != "error"
	case "paused", "stopped":
		return up || state == "pausedDL"
	case "resumed", "running":
		return !up && state != "pausedDL"
	case "active":
		return active
	case "inactive":
		return !active
	case "stalled", "stalled_downloading":
		return state == "stalledDL"
	case "errored":
		return state == "error"
	case "seeding", "stalled_uploading", "checking", "moving":
		return false
	}
	return true
}

func (s *Server) qbitInfo(w http.ResponseWriter, r *http.Request) {
	want := s.hashes(r.FormValue("hashes"))
	out := []map[string]any{}
	for i, v := range s.qbitList() {
		t := qbitTorrent(v)
		t["priority"] = i + 1
		if r.Form.Has("category") && v.Category != r.FormValue("category") ||
			r.Form.Has("tag") && !slices.Contains(v.Tags, r.FormValue("tag")) && (r.FormValue("tag") != "" || len(v.Tags) > 0) ||
			len(want) > 0 && !slices.ContainsFunc(want, func(h string) bool { return strings.EqualFold(h, v.Hash) }) ||
			!matchFilter(r.FormValue("filter"), t["state"].(string)) {
			continue
		}
		out = append(out, t)
	}
	if key := r.FormValue("sort"); key != "" && len(out) > 0 {
		if _, ok := out[0][key]; !ok {
			http.Error(w, "Invalid sort parameter", http.StatusBadRequest)
			return
		}
		slices.SortStableFunc(out, func(a, b map[string]any) int { return compareAny(a[key], b[key]) })
		if qbitBool(r.FormValue("reverse")) {
			slices.Reverse(out)
		}
	}
	off, _ := strconv.Atoi(r.FormValue("offset"))
	if off < 0 {
		off += len(out)
	}
	if off > 0 && off < len(out) {
		out = out[off:]
	}
	if n, _ := strconv.Atoi(r.FormValue("limit")); n > 0 {
		out = out[:min(n, len(out))]
	}
	writeJSON(w, 200, out)
}

func compareAny(a, b any) int {
	switch x := a.(type) {
	case bool:
		if y, ok := b.(bool); ok && x != y {
			if x {
				return 1
			}
			return -1
		}
	case int:
		if y, ok := b.(int); ok {
			return cmp.Compare(x, y)
		}
	case int64:
		if y, ok := b.(int64); ok {
			return cmp.Compare(x, y)
		}
	case float64:
		if y, ok := b.(float64); ok {
			return cmp.Compare(x, y)
		}
	case string:
		if y, ok := b.(string); ok {
			return strings.Compare(x, y)
		}
	}
	return 0
}

func (s *Server) qbitItem(w http.ResponseWriter, r *http.Request) (engine.View, bool) {
	if r.FormValue("hash") == "" {
		http.Error(w, "Missing parameter: hash", http.StatusBadRequest)
		return engine.View{}, false
	}
	v, ok := s.Engine.Item(s.Engine.ResolveHash(r.FormValue("hash")))
	ok = ok && !qbitHidden(v)
	if !ok {
		http.Error(w, "Not Found", http.StatusNotFound)
	}
	return v, ok
}

func (s *Server) qbitEmptyFor(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.qbitItem(w, r); ok {
		writeJSON(w, 200, []any{})
	}
}

func (s *Server) qbitProperties(w http.ResponseWriter, r *http.Request) {
	v, ok := s.qbitItem(w, r)
	if !ok {
		return
	}
	t := qbitTorrent(v)
	writeJSON(w, 200, map[string]any{
		"hash": v.Hash, "infohash_v1": t["infohash_v1"], "infohash_v2": t["infohash_v2"], "name": v.Name, "save_path": v.SavePath, "download_path": "",
		"addition_date": v.AddedAt, "completion_date": t["completion_on"],
		"is_private": v.Private, "total_size": t["total_size"], "total_downloaded": t["downloaded"], "total_uploaded": 0,
		"dl_speed": t["dlspeed"], "up_speed": 0, "eta": t["eta"],
		"seeding_time": 0, "share_ratio": 1, "seeds": -1, "seeds_total": -1, "peers": v.Peers, "peers_total": -1,
		"nb_connections": v.Conns, "dl_limit": -1, "up_limit": -1, "last_seen": -1,
	})
}

func (s *Server) qbitFiles(w http.ResponseWriter, r *http.Request) {
	v, ok := s.qbitItem(w, r)
	if !ok {
		return
	}
	root := v.ContentPath[strings.LastIndexAny(v.ContentPath, `/\`)+1:]
	var indexes []int
	if r.Form.Has("indexes") {
		for value := range strings.SplitSeq(r.FormValue("indexes"), "|") {
			i, err := strconv.Atoi(value)
			if err != nil || i < 0 || i >= len(v.Files) {
				http.Error(w, "Invalid file index", http.StatusConflict)
				return
			}
			indexes = append(indexes, i)
		}
	} else {
		for i := range v.Files {
			indexes = append(indexes, i)
		}
	}
	out := make([]map[string]any, 0, len(indexes))
	for _, i := range indexes {
		f := v.Files[i]
		priority := 1
		if f.Skip {
			priority = 0
		}
		out = append(out, map[string]any{"index": i, "name": root + "/" + f.Path, "size": f.Size,
			"progress": qbitProgress(f.Size, f.Completed, f.Done), "priority": priority, "is_seed": f.Done, "availability": -1})
	}
	writeJSON(w, 200, out)
}

func (s *Server) qbitAdd(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(r.FormValue("urls")) == "" && (r.MultipartForm == nil || len(r.MultipartForm.File["torrents"]) == 0) {
		http.Error(w, "Aucun torrent fourni", http.StatusBadRequest)
		return
	}
	minutes, _ := strconv.Atoi(r.FormValue("seedingTimeLimit"))
	added, err := s.addAll(r, "torrents", engine.AddRequest{
		SeedMinutes: max(0, minutes),
		Category:    r.FormValue("category"), Tags: splitList(r.FormValue("tags")), Automatic: true,
		Paused: qbitBool(r.FormValue("paused")) || qbitBool(r.FormValue("stopped")),
	})
	var reject *engine.RejectError
	switch {
	case added > 0:
		io.WriteString(w, "Ok.")
	case errors.Is(err, engine.ErrInvalidTorrent):
		http.Error(w, err.Error(), http.StatusUnsupportedMediaType)
	case errors.As(err, &reject):
		// 409 makes Radarr and Sonarr skip this release and try the next one.
		http.Error(w, reject.Msg, http.StatusConflict)
	default:
		io.WriteString(w, "Fails.")
	}
}
