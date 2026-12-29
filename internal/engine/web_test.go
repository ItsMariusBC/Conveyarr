package engine_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/engine"
)

func TestWebTorBox(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { together(s); s.SeedHours = 72; s.CachedOnly = true })
	film := r.seed("SLOW.EXPIRED.mkv", 30000)
	h, err := r.eng.Add(engine.AddRequest{Link: "https://cdn.rapidgator.net/SLOW.EXPIRED.mkv?key=private", Category: "cinema", Password: "secret", Choose: true})
	if err != nil {
		t.Fatal(err)
	}
	r.until("TorBox", 5*time.Second, r.phase(h, engine.Remote))
	r.stop()
	r.start(func(s *engine.Settings) { s.SeedHours = 72 })
	r.until("download", 30*time.Second, r.phase(h, engine.Done))
	r.same("cinema/SLOW.EXPIRED/SLOW.EXPIRED.mkv", film)
	if v, _ := r.eng.Item(h); v.Source != engine.Web || v.Provider != "torbox" || v.Choosing {
		t.Error(v)
	}
	if shared, _ := r.eng.Shared(t.Context()); len(shared) != 0 || r.eng.SeedCount() != 0 {
		t.Fatal("web download shared")
	}
	if err := r.eng.Delete(h, true); err != nil {
		t.Fatal(err)
	}
	r.until("removal", 8*time.Second, func() bool { return r.fake.Calls()["torbox/webdl/controlwebdownload"] == 1 })
	calls := r.fake.Calls()
	if calls["torbox/webdl/createwebdownload"] != 1 || calls["torbox/webdl/requestdl"] < 2 || calls["/downloader/add"] != 0 {
		t.Error(calls)
	}
}

func TestWebDebridLink(t *testing.T) {
	r := newRig(t, nil)
	film := r.seed("EXPIRED.mkv", 30000)
	h, err := r.eng.Add(engine.AddRequest{Link: "https://1fichier.com/EXPIRED.mkv?key=private", Password: "secret", Paused: true})
	if err != nil {
		t.Fatal(err)
	}
	r.stop()
	r.start(nil)
	if err := r.eng.SetPaused(h, false); err != nil {
		t.Fatal(err)
	}
	r.until("download", 20*time.Second, r.phase(h, engine.Done))
	r.same("EXPIRED/EXPIRED.mkv", film)
	if err := r.eng.Delete(h, true); err != nil {
		t.Fatal(err)
	}
	r.until("removal", 8*time.Second, func() bool { return r.fake.Calls()["/downloader/remove"] == 1 })
	if calls := r.fake.Calls(); calls["/downloader/add"] != 1 || calls["/downloader/list"] < 2 || calls["/seedbox/add"] != 0 {
		t.Error(calls)
	}
}

func TestWebRefusals(t *testing.T) {
	r := newRig(t, nil)
	r.seed("Folder/a.mkv", 42)
	r.seed("Folder/b.mkv", 42)
	for _, tc := range []struct{ link, want string }{
		{"ftp://1fichier.com/file", "HTTP"},
		{"https://bad1fichier.com/file", "hébergeur"},
		{"https://1fichier.com.example.com/file", "hébergeur"},
		{"https://down.example/file", "indisponible"},
		{"https://1fichier.com/Folder", "dossier"},
		{"https://1fichier.com/gone?key=private", "introuvable"},
	} {
		if _, err := r.eng.Add(engine.AddRequest{Link: tc.link}); err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "private") {
			t.Error(tc.want, err)
		}
	}
	if calls := r.fake.Calls(); calls["/downloader/add"] != 2 || calls["/downloader/hosts"] != 1 {
		t.Error(calls)
	}
}

func TestWebQuota(t *testing.T) {
	r := newRig(t, nil)
	r.fake.Fault = func(req *http.Request) (int, string) {
		if req.URL.Path == "/api/v2/downloader/add" {
			return 422, "maxLinkHost"
		}
		return 0, ""
	}
	h, err := r.eng.Add(engine.AddRequest{Link: "https://1fichier.com/file"})
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := r.eng.Item(h); v.Phase != engine.Pending || v.RetryAt <= time.Now().Unix() || !strings.Contains(v.Notice, "quota") {
		t.Fatal(v)
	}
}

func TestWebRouting(t *testing.T) {
	r := newRig(t, together)
	r.seed("Film.mkv", 1200)
	h, err := r.eng.Add(engine.AddRequest{Link: "https://rg.to/Film.mkv", Paused: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.eng.SendTo(h, "debridlink", false); err == nil {
		t.Fatal("sent a link to an unsupported provider")
	}
	r.refuse("/api/v2/downloader/add", 422, "maintenanceHost")
	h, err = r.eng.Add(engine.AddRequest{Link: "https://file.example/Film.mkv"})
	if err != nil || r.where(h) != "torbox" || r.fake.Calls()["/downloader/add"] != 1 {
		t.Fatal(err, r.where(h), r.fake.Calls())
	}
}
