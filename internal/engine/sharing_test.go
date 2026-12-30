package engine_test

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
	"github.com/ItsMariusBC/Conveyarr/internal/engine"
)

// shared returns a torrent of an account by its name.
func (r *rig) shared(name string) engine.Shared {
	r.Helper()
	list, boxes := r.eng.Shared(r.Context())
	for _, b := range boxes {
		if b.Error != "" {
			r.Error(b)
		}
	}
	for _, s := range list {
		if s.Name == name {
			return s
		}
	}
	return engine.Shared{}
}

func on(s engine.Shared) []engine.Target {
	return []engine.Target{{Provider: s.Provider, ID: s.ID, Hash: s.Hash}}
}

func (r *rig) ok(errs []error) {
	r.Helper()
	for _, err := range errs {
		if err != nil {
			r.Error(err)
		}
	}
}

// put adds a torrent as its owner does on the website.
func (r *rig) put(service int, name string) {
	r.Helper()
	link, hash := magnet(name)
	if _, err := r.eng.DebridClients()[service].Add(r.Context(), debrid.Request{Hash: hash, Magnet: link}); err != nil {
		r.Fatal(err)
	}
}

func (r *rig) finish(name string) string {
	r.Helper()
	r.seed(name, 1000)
	hash := r.add(name)
	r.until("done", 40*time.Second, r.phase(hash, engine.Done))
	return hash
}

func (r *rig) left(name string) func() bool {
	return func() bool { return !slices.Contains(append(r.fake.Names(), r.fake.BoxNames()...), name) }
}

func TestPlansGoBeforeTheSettings(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { s.RemoveRemote, s.SeedHours = true, 1 })
	r.fake.Ratio = 2
	var hashes []string
	for _, n := range []string{"SLOW.kept.mkv", "SLOW.ratio.mkv", "SLOW.far.mkv"} {
		r.seed(n, 1000)
		hashes = append(hashes, r.add(n))
	}
	for _, h := range hashes {
		r.until("done", 40*time.Second, r.phase(h, engine.Done))
	}
	r.ok(r.eng.SetPlan(t.Context(), on(r.shared("SLOW.kept.mkv")), engine.Plan{Mode: engine.PlanKeep}))
	r.ok(r.eng.SetPlan(t.Context(), on(r.shared("SLOW.ratio.mkv")), engine.Plan{Mode: engine.PlanRatio, Ratio: 1.5}))
	r.ok(r.eng.SetPlan(t.Context(), on(r.shared("SLOW.far.mkv")), engine.Plan{Mode: engine.PlanRatio, Ratio: 3}))
	for _, h := range hashes {
		if err := r.eng.Delete(h, true); err != nil {
			t.Fatal(err)
		}
	}
	r.until("ratio reached", 20*time.Second, r.left("SLOW.ratio.mkv"))
	time.Sleep(3 * time.Second)
	if s := r.shared("SLOW.far.mkv"); s.Goal != 3 || s.Until != 0 || !s.Managed || s.Ratio != 2 {
		t.Errorf("wrong %+v", s)
	}
	if s := r.shared("SLOW.kept.mkv"); s.Plan.Mode != engine.PlanKeep || !s.Managed {
		t.Errorf("wrong %+v", s)
	}
	if n := r.eng.SeedCount(); n != 2 {
		t.Errorf("%d shared", n)
	}
	r.stop()
	r.start(func(s *engine.Settings) { s.RemoveRemote = true }) // and no duration
	time.Sleep(3 * time.Second)
	if s := r.shared("SLOW.kept.mkv"); s.Plan.Mode != engine.PlanKeep {
		t.Error("plan lost at the restart")
	}
	r.ok(r.eng.SetPlan(t.Context(), on(r.shared("SLOW.kept.mkv")), engine.Plan{})) // as the settings say, so now
	r.until("back to the settings", 20*time.Second, r.left("SLOW.kept.mkv"))
}

// A plan works even if the settings leave everything on the account.
func TestPlanAtTheAddition(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { s.RemoveRemote = false })
	r.seed("Film.mkv", 1000)
	link, _ := magnet("Film.mkv")
	if _, err := r.eng.Add(engine.AddRequest{Magnet: link, Plan: engine.Plan{Mode: "always"}}); err == nil {
		t.Error("accepted an unknown plan")
	}
	hash, err := r.eng.Add(engine.AddRequest{Magnet: link, Category: "radarr", Plan: engine.Plan{Mode: engine.PlanHours, Hours: 5}})
	if err != nil {
		t.Fatal(err)
	}
	r.until("done", 20*time.Second, r.phase(hash, engine.Done))
	r.eng.Delete(hash, true)
	s := r.shared("Film.mkv")
	if left := time.Until(time.Unix(s.Until, 0)); left < 4*time.Hour || left > 5*time.Hour {
		t.Errorf("wrong end %+v", s)
	}
	r.ok(r.eng.SetPlan(t.Context(), on(s), engine.Plan{Mode: engine.PlanHours}))
	r.until("stopped now", 20*time.Second, r.left("Film.mkv"))
}

// A finished transfer may stay in the list, waiting for its import.
func TestPlanDuringTheTransfer(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { together(s); s.SeedHours = 48 })
	r.fake.Ratio = 2
	hash := r.finish("Film.mkv")
	r.ok(r.eng.SetPlan(t.Context(), on(r.shared("Film.mkv")), engine.Plan{Mode: engine.PlanHours}))
	r.until("stopped", 20*time.Second, r.left("Film.mkv"))
	if v, ok := r.eng.Item(hash); !ok || v.Phase != engine.Done {
		t.Error("lost the transfer", v)
	}

	// TorBox gives another ID to a torrent that leaves its queue.
	r.seed("QUEUED.SLOW.mkv", 1000)
	link, _ := magnet("QUEUED.SLOW.mkv")
	if _, err := r.eng.Share(t.Context(), engine.AddRequest{Magnet: link, Provider: "torbox", Plan: engine.Plan{Mode: engine.PlanRatio, Ratio: 1.5}}); err != nil {
		t.Fatal(err)
	}
	if s := r.shared("QUEUED.SLOW.mkv"); s.State != "queued" || !s.Managed {
		t.Errorf("wrong %+v", s)
	}
	r.ok(r.eng.DoShared(t.Context(), on(r.shared("QUEUED.SLOW.mkv")), debrid.Start))
	time.Sleep(8 * time.Second)
	r.ok(r.eng.DoShared(t.Context(), on(r.shared("QUEUED.SLOW.mkv")), debrid.Reannounce)) // so the ratio is read again
	r.until("ratio reached", 20*time.Second, r.left("QUEUED.SLOW.mkv"))
}

// The list is kept for a while, but not when Conveyarr itself changes the account.
func TestListFollowsTheTransfers(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { s.RemoveRemote, s.SeedHours = true, 0 })
	r.seed("Film.SLOW.mkv", 1000)
	r.shared("Film.SLOW.mkv")
	hash := r.add("Film.SLOW.mkv")
	r.until("added", 10*time.Second, r.phase(hash, engine.Remote))
	if s := r.shared("Film.SLOW.mkv"); s.ID == "" || !s.Transfer {
		t.Errorf("not listed yet %+v", s)
	}
	r.until("done", 20*time.Second, r.phase(hash, engine.Done))
	r.shared("Film.SLOW.mkv")
	r.eng.Delete(hash, true)
	r.until("removed", 20*time.Second, r.left("Film.SLOW.mkv"))
	r.until("no longer listed", 2*time.Second, func() bool { return r.shared("Film.SLOW.mkv").ID == "" })
}

func TestGeneralRatio(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { s.RemoveRemote, s.SeedHours, s.SeedRatio = true, 48, 1.5 })
	r.fake.Ratio = 1.2
	hash := r.finish("SLOW.mkv")
	r.eng.Delete(hash, true)
	time.Sleep(4 * time.Second)
	if s := r.shared("SLOW.mkv"); s.Goal != 1.5 || s.Until == 0 {
		t.Fatalf("wrong %+v", s)
	}
	r.eng.Config.Update(func(s *engine.Settings) error { s.SeedRatio = 1; return nil })
	r.until("ratio reached", 20*time.Second, r.left("SLOW.mkv"))
}

// What the user added elsewhere leaves only when asked for.
func TestForeignTorrents(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { together(s); s.SeedHours = 0 })
	for _, name := range []string{"Mine.mkv", "Other.mkv", "Box.mkv"} {
		r.seed(name, 1000)
	}
	r.put(0, "Mine.mkv")
	r.put(0, "Other.mkv")
	r.put(1, "Box.mkv")
	mine, other := r.shared("Mine.mkv"), r.shared("Other.mkv")
	if mine.Managed || mine.Transfer || mine.Provider != "debridlink" || r.shared("Box.mkv").Provider != "torbox" {
		t.Fatalf("wrong %+v", mine)
	}
	r.ok(r.eng.SetPlan(t.Context(), append(on(mine), on(other)...), engine.Plan{Mode: engine.PlanHours, Hours: 3}))
	if s := r.shared("Mine.mkv"); !s.Managed || s.Until == 0 {
		t.Errorf("wrong %+v", s)
	}
	r.ok(r.eng.SetPlan(t.Context(), on(other), engine.Plan{}))
	r.ok(r.eng.SetPlan(t.Context(), on(mine), engine.Plan{Mode: engine.PlanHours}))
	r.until("end of the plan", 20*time.Second, r.left("Mine.mkv"))
	time.Sleep(3 * time.Second)
	if s := r.shared("Other.mkv"); s.ID == "" || s.Managed {
		t.Errorf("wrong %+v", s)
	}

	errs := r.eng.RemoveShared(t.Context(), append(append(on(r.shared("Other.mkv")), on(r.shared("Box.mkv"))...), on(mine)...))
	r.ok(errs) // the last one has already left
	if len(r.fake.Names())+len(r.fake.BoxNames()) != 0 {
		t.Error("left", r.fake.Names(), r.fake.BoxNames())
	}
}

func TestStopSharingKeepsTheFiles(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { s.RemoveRemote, s.SeedHours = true, 48 })
	data := r.seed("Film.mkv", 1000)
	hash := r.finish("Film.mkv")
	r.seed("SLOW.mkv", 1000)
	busy := r.add("SLOW.mkv")
	errs := r.eng.RemoveShared(t.Context(), append(on(r.shared("Film.mkv")), on(r.shared("SLOW.mkv"))...))
	if errs[0] != nil || errs[1] == nil || !strings.Contains(errs[1].Error(), "Transferts") {
		t.Error(errs)
	}
	if !slices.Equal(r.fake.Names(), []string{"SLOW.mkv"}) {
		t.Error("wrong torrents left", r.fake.Names())
	}
	r.same("radarr/Film/Film.mkv", data)
	if v, _ := r.eng.Item(hash); v.Phase != engine.Done {
		t.Error("lost", v)
	}
	r.until("the other one goes on", 30*time.Second, r.phase(busy, engine.Done))
}

func TestShareWithoutDownload(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { together(s); s.SeedHours = 48 })
	r.seed("SLOW.mkv", 1000)
	link, hash := magnet("SLOW.mkv")
	if got, err := r.eng.Share(t.Context(), engine.AddRequest{Magnet: link, Provider: "torbox"}); err != nil || got != hash {
		t.Fatal(got, err)
	}
	if _, ok := r.eng.Item(hash); ok || !slices.Equal(r.fake.BoxNames(), []string{"SLOW.mkv"}) || len(r.fake.Names()) != 0 {
		t.Error("wrong place", r.fake.BoxNames(), r.fake.Names())
	}
	if _, err := r.eng.Share(t.Context(), engine.AddRequest{Magnet: link, Provider: "torbox"}); err == nil {
		t.Error("added twice")
	}
	time.Sleep(3 * time.Second)
	if s := r.shared("SLOW.mkv"); !s.Managed || s.State != "downloading" || s.Until != 0 {
		t.Errorf("wrong %+v", s)
	}
	// Only its owner knows when it is no longer useful, even before its end.
	r.ok(r.eng.SetPlan(t.Context(), on(r.shared("SLOW.mkv")), engine.Plan{Mode: engine.PlanHours, Hours: 1}))
	time.Sleep(6 * time.Second)
	r.ok(r.eng.Fetch(t.Context(), on(r.shared("SLOW.mkv")), "radarr"))
	r.until("downloaded here at last", 30*time.Second, r.phase(hash, engine.Done))
	if s := r.shared("SLOW.mkv"); r.where(hash) != "torbox" || !s.Transfer || s.Busy || s.Plan.Mode != engine.PlanHours || s.Until == 0 {
		t.Errorf("wrong %+v", s)
	}
}

func TestSharingCapabilities(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) {
		together(s)
		s.OtherDebrids["alldebrid"] = engine.DebridAccess{Key: "all", Scope: "all"}
		s.OtherDebrids["realdebrid"] = engine.DebridAccess{Key: "real", Scope: "real"}
		s.OtherDebrids["premiumize"] = engine.DebridAccess{Key: "pm", Scope: "pm"}
	})
	want := map[string]bool{"debridlink": true, "torbox": true, "alldebrid": false, "realdebrid": false, "premiumize": false}
	status := r.eng.Status()
	if len(status.Debrids) != len(want) {
		t.Fatal(status.Debrids)
	}
	for _, d := range status.Debrids {
		if d.NoSharing == want[d.ID] {
			t.Error("wrong sharing status", d)
		}
	}
	_, services := r.eng.Shared(t.Context())
	for _, b := range services {
		if slices.Contains(b.Actions, debrid.ActionShare) != want[b.ID] {
			t.Error("wrong sharing control", b)
		}
	}
}

func TestOwnActions(t *testing.T) {
	r := newRig(t, together)
	r.seed("SLOW.PAUSED.mkv", 1000)
	r.seed("Link.mkv", 1000)
	r.put(1, "SLOW.PAUSED.mkv")
	r.put(0, "Link.mkv")
	paused, link := r.shared("SLOW.PAUSED.mkv"), r.shared("Link.mkv")
	if paused.State != "paused" {
		t.Fatalf("wrong %+v", paused)
	}
	name, tags, keep := "Mon film", []string{"garder", "4K"}, true
	r.ok(r.eng.EditShared(t.Context(), on(paused), debrid.Edit{Name: &name, Tags: &tags, Protected: &keep}))
	if s := r.shared("Mon film"); !slices.Equal(s.Tags, tags) || !s.Protected || s.Hash != paused.Hash {
		t.Errorf("wrong %+v", s)
	}
	r.ok(r.eng.DoShared(t.Context(), on(paused), debrid.Resume))
	if s := r.shared("Mon film"); s.State != "downloading" {
		t.Errorf("wrong %+v", s)
	}
	r.until("shared", 45*time.Second, func() bool { return r.shared("Mon film").State == "sharing" })
	r.ok(r.eng.DoShared(t.Context(), on(paused), debrid.Stop))
	if s := r.shared("Mon film"); s.State != "kept" {
		t.Errorf("wrong %+v", s)
	}
	errs := r.eng.DoShared(t.Context(), append(on(paused), on(link)...), debrid.Reannounce)
	if errs[0] != nil || errs[1] == nil {
		t.Error(errs)
	}

	file, data, err := r.eng.ExportShared(t.Context(), on(paused)[0])
	if err != nil || file != "Mon film.torrent" || len(data) == 0 {
		t.Error(file, err)
	}
	files, err := r.eng.SharedFiles(t.Context(), on(link)[0])
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	if u, err := r.eng.SharedLink(t.Context(), on(link)[0], files[0].ID); err != nil || !strings.HasPrefix(u, r.url) {
		t.Error(u, err)
	}
	first, err1 := r.eng.SharedLink(t.Context(), on(link)[0], "")
	second, err2 := r.eng.SharedLink(t.Context(), on(link)[0], "")
	if cmp.Or(err1, err2) != nil || first != "" || !strings.HasSuffix(second, ".zip") {
		t.Error(first, second, err1, err2)
	}
	if _, err := r.eng.SharedLink(t.Context(), on(link)[0], "other"); err == nil {
		t.Error("gave a link to an unknown file")
	}
}

func TestChooseFiles(t *testing.T) {
	for _, service := range []string{"debridlink", "torbox"} {
		t.Run(service, func(t *testing.T) {
			r := newRig(t, together)
			r.seed("Saison/one.mkv", 1000)
			want := r.seed("Saison/two.mkv", 2000)
			r.seed("Saison/notes.txt", 10)
			link, _ := magnet("Saison")
			hash, err := r.eng.Add(engine.AddRequest{Magnet: link, Category: "radarr", Provider: service, Choose: true})
			if err != nil {
				t.Fatal(err)
			}
			time.Sleep(4 * time.Second)
			v, _ := r.eng.Item(hash)
			if !v.Choosing || v.Phase != engine.Remote || v.Provider != service || v.FileCount != 3 {
				t.Fatalf("does not wait %+v", v)
			}
			if early, _ := filepath.Glob(filepath.Join(r.dir, "downloads", ".incomplete", "*", "*")); len(early) != 0 {
				t.Errorf("downloaded before the choice: %q", early)
			}
			if err := r.eng.ChooseFiles(t.Context(), hash, nil); err == nil {
				t.Error("accepted no file")
			}
			if err := r.eng.ChooseFiles(t.Context(), hash, []string{"two.mkv", "notes.txt"}); err != nil {
				t.Fatal(err)
			}
			r.until("done", 40*time.Second, r.phase(hash, engine.Done))
			r.same("radarr/Saison/two.mkv", want)
			if _, err := os.Stat(filepath.Join(r.dir, "downloads/radarr/Saison/one.mkv")); err == nil {
				t.Error("published a file that was left out")
			}
			if err := r.eng.ChooseFiles(t.Context(), hash, []string{"one.mkv"}); err == nil {
				t.Error("chose twice")
			}
		})
	}
}

func TestNewTorrentsFromBothAccounts(t *testing.T) {
	r := newRig(t, together)
	r.seed("Ancien.mkv", 1024)
	r.put(0, "Ancien.mkv")
	at, err := r.eng.PrepareFetch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.eng.Config.Update(func(s *engine.Settings) error {
		s.FetchSince, s.FetchCategory = at, "Ailleurs"
		s.MinVideoMB = 1
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	link := r.seed("Film/Film.mkv", 1<<20)
	r.seed("Film/Bonus.mkv", 500)
	sub := r.seed("Film/Film.srt", 10)
	box := r.seed("Autre.mkv", 1<<20)
	r.put(0, "Film")
	r.put(1, "Autre.mkv")
	r.stop()
	r.start(together)
	for _, name := range []string{"Film", "Autre.mkv"} {
		_, hash := magnet(name)
		r.until("recovered "+name, 30*time.Second, r.phase(hash, engine.Done))
	}
	if len(r.eng.List()) != 2 {
		t.Fatal("old download recovered", r.eng.List())
	}
	r.same("Ailleurs/Film/Film.mkv", link)
	r.same("Ailleurs/Film/Film.srt", sub)
	r.same("Ailleurs/Autre/Autre.mkv", box)
	_, hash := magnet("Film")
	if err := r.eng.Delete(hash, true); err != nil {
		t.Fatal(err)
	}
	r.stop()
	r.start(together)
	time.Sleep(4 * time.Second)
	if _, ok := r.eng.Item(hash); ok || r.shared("Film").ID == "" {
		t.Fatal("deletion changed the account or the transfer came back")
	}
}
