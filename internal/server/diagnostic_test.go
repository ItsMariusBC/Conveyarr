package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/aria2"
	"github.com/ItsMariusBC/Conveyarr/internal/arr"
	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
	"github.com/ItsMariusBC/Conveyarr/internal/debridlink"
	"github.com/ItsMariusBC/Conveyarr/internal/engine"
)

// strew puts a different text in every string of a value, whatever its place.
// A field added later is covered without any change here.
func strew(t *testing.T, v reflect.Value, next func() string) {
	t.Helper()
	switch v.Kind() {
	case reflect.String:
		v.SetString(next())
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				strew(t, v.Field(i), next)
			}
		}
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 2, 2))
		for i := range v.Len() {
			strew(t, v.Index(i), next)
		}
	case reflect.Map:
		v.Set(reflect.MakeMap(v.Type()))
		key, elem := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
		strew(t, key, next)
		strew(t, elem, next)
		v.SetMapIndex(key, elem)
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		strew(t, v.Elem(), next)
	case reflect.Int64:
		v.SetInt(time.Now().Add(time.Hour).Unix()) // the end of a revoked session
	case reflect.Bool, reflect.Int, reflect.Int32, reflect.Uint32, reflect.Uint64, reflect.Float64:
	default:
		t.Fatalf("teach this test, and the diagnostic, about %s", v.Type())
	}
}

func diagnosticServer(t *testing.T) *Server {
	t.Helper()
	s := appServer(t)
	s.Version = "1.0.0"
	s.Logs = NewLogs(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelDebug}))
	dl := debridlink.New("", func() string { return "" })
	dl.HTTP.Transport = accountTransport(func(*http.Request) string { return `{"success":false,"error":"badToken"}` })
	err := s.Engine.Config.Update(func(set *engine.Settings) error { set.DebridKey = "wrong"; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if s.Engine, err = engine.New(s.DB, s.Engine.Config, []debrid.Client{dl}, &aria2.Client{}, s.Engine.Root()); err != nil {
		t.Fatal(err)
	}
	return s
}

func diagnose(t *testing.T, s *Server, handler http.Handler) string {
	t.Helper()
	w := visit(t, s, handler, "GET", "/api/diagnostic", "")
	h := w.Header()
	if w.Code != 200 || !strings.HasPrefix(h.Get("Content-Type"), "text/plain") || h.Get("Cache-Control") != "no-store" ||
		!strings.HasPrefix(h.Get("Content-Disposition"), `attachment; filename="conveyarr-diagnostic-`) {
		t.Fatalf("diagnostic: %d %v %s", w.Code, h, w.Body)
	}
	return w.Body.String()
}

func TestDiagnosticHidesEveryTextOfTheSettings(t *testing.T) {
	for _, shape := range []string{"secret%c%c", "S3cr3t-%c%c-9f8e7d6c5b4a", "un secret%c%c avec des mots", "https://user:secret%c%c@127.0.0.1:1/hook?key=1"} {
		s := diagnosticServer(t)
		n := 0
		text := func(n int) string { return fmt.Sprintf(shape, 'a'+n/26, 'a'+n%26) }
		if err := s.Engine.Config.Update(func(set *engine.Settings) error {
			strew(t, reflect.ValueOf(set).Elem(), func() string { n++; return text(n) })
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		saved, _ := json.Marshal(s.Engine.Config.Get())
		log := slog.New(s.Logs)
		for i := 1; i <= n; i++ {
			secret := text(i)
			if !strings.Contains(string(saved), secret) {
				continue // not a value that this setting accepts
			}
			log.Warn("essai avec "+secret, "nom", secret, "err", fmt.Errorf("Get %q: connection refused", "http://host/?apikey="+secret), "app", secret, "version", secret, "sujet", secret, "nouveau", secret)
			log.Warn("clé=" + secret)
		}
		out := diagnose(t, s, s.Handler())
		if n < 25 || !strings.Contains(out, "essai") || !strings.Contains(out, "connection refused") {
			t.Fatalf("%d texts in\n%s", n, out)
		}
		low := strings.ToLower(out)
		for _, part := range []string{"secret", "s3cr3t", "9f8e", "user:", "127.0.0.1"} {
			if i := strings.Index(low, part); i >= 0 {
				t.Errorf("%s is in the diagnostic: %s", part, low[max(0, i-80):min(len(low), i+80)])
			}
		}
	}
}

func TestDiagnosticHidesTorrentsAndFiles(t *testing.T) {
	s := diagnosticServer(t)
	hash := func(c string) string { return strings.Repeat(c, 40) }
	items := []engine.Item{
		{Hash: hash("a"), Name: "Mon Film Secret", Category: "films", Tags: []string{"etiquette"}, Phase: engine.Failed, Error: "unlink /data/Mon Film Secret/video.mkv: permission denied"},
		{Hash: hash("b"), Name: "Autre.Film.2020.1080p-TEAM", Phase: engine.Pending},
		{Hash: hash("c"), Name: "Film en pause", Phase: engine.Pending, Paused: true},
	}
	var errs error
	for i := range items {
		errs = errors.Join(errs, s.DB.PutItem(items[i].Hash, &items[i]))
	}
	if errs != nil {
		t.Fatal(errs)
	}
	var err error
	if s.Engine, err = engine.New(s.DB, s.Engine.Config, s.Engine.Services(), &aria2.Client{}, s.Engine.Root()); err != nil {
		t.Fatal(err)
	}
	log := slog.New(s.Logs)
	log.Info("retiré de la file", "nom", "Mon Film Secret")
	log.Info("téléchargement terminé", "nom", "Mon Film Secret", "dossier", "/data/films/Mon Film Secret", "vitesse moyenne", "12.5 Mo/s")
	log.Warn("téléchargement interrompu", "fichier", "Mon Film Secret/video.mkv", "essai", 3, "raison", "The response status is not successful. status=403 https://cdn.example/dl/jeton/video.mkv")
	log.Error("publication impossible", "nom", "Mon Film Secret", "err", errors.New("rename /data/Mon Film Secret/video.mkv: no space left on device"))
	log.Warn("ajout différé", "nom", "Mon Film Secret", "raison", &debrid.Error{Service: "Debrid-Link", Code: "maxTorrent", Message: debrid.French["maxTorrent"]}, "nouvel essai dans", 90*time.Second)
	log.Warn("ajout différé", "nom", "Mon Film Secret", "raison", &debrid.Error{Service: "Debrid-Link", Code: "NEW_CODE", Message: "about Mon Film Secret"})
	log.Info("compte créé", "utilisateur", "mariette")
	log.Info("démarrage d'aria2 impossible")
	log.Info("Conveyarr démarré", "version", "1.0.0", "adresse", "192.168.1.20:8585")
	out := diagnose(t, s, s.Handler())
	for _, hidden := range []string{"Mon Film", "Secret", "Autre", "1080p", "Film en pause", "video", "films", "etiquette", "/data", "cdn.example", "mariette", "192.168", hash("a"), s.Engine.Root()} {
		if strings.Contains(out, hidden) {
			t.Errorf("%q is in the diagnostic", hidden)
		}
	}
	for _, shown := range []string{
		"Conveyarr : 1.0.0", "Usenet : non", "En attente : 1", "En pause : 1", "En échec : 1", "Terminés : 0",
		"retiré de la file", "démarrage d'aria2 impossible", "vitesse moyenne=12.5 Mo/s", "essai=3", "status=403", "no space left on device",
		"maxTorrent", "NEW_CODE", "nouvel essai dans=1m30s", "utilisateur=[masqué]", "Conveyarr démarré version=1.0.0",
	} {
		if !strings.Contains(out, shown) {
			t.Errorf("%q is missing", shown)
		}
	}
	if strings.Index(out, "retiré de la file") > strings.Index(out, "Conveyarr démarré version") {
		t.Error("the journal is not in order")
	}
	if t.Failed() {
		t.Log(out)
	}
}

func TestDiagnosticOfTheServices(t *testing.T) {
	s := diagnosticServer(t)
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "good" {
			w.WriteHeader(401)
			return
		}
		io.WriteString(w, `{"appName":"Radarr","version":"5.1.2.3"}`)
	}))
	defer app.Close()
	if err := s.Engine.Config.Update(func(set *engine.Settings) error {
		set.BlockedMinutes, set.MinVideoMB, set.AllowExt = 90, 50, []string{"mkv", "srt"}
		set.FetchSince, set.FetchCategory = time.Now(), "paul"
		set.AlertTo, set.AlertURL = "discord", "https://discord.com/api/webhooks/1/abc"
		set.Arrs = []arr.Instance{
			{ID: "1", Kind: arr.Radarr, Name: "Chez Paul", URL: app.URL, APIKey: "good", Category: "a", ClientID: 3},
			{ID: "2", Kind: arr.Sonarr, Name: "Chez Paul 2", URL: app.URL, APIKey: "bad", Category: "b"},
			{ID: "3", Kind: arr.Lidarr, Name: "Chez Paul 3", URL: app.URL, APIKey: "bad", Category: "c"},
			{ID: "4", Kind: "chez-paul", Name: "Chez Paul 4", URL: app.URL, APIKey: "bad", Category: "d"},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	slog.New(s.Logs).Warn("client impossible à vérifier", "app", "Chez Paul 2", "err", errors.New("Chez Paul 2 injoignable : connection refused"))
	slog.New(s.Logs).Warn("liste du compte illisible", "err", errors.New("liste Premiumize incomplète"))
	slog.New(s.Logs).Warn("récupération des torrents à reprendre", "service", "Debrid-Link", "err", errors.New("connection refused"))
	slog.New(s.Logs).Info("débit de Debrid-Link mesuré", "débit", "48.2 Mo/s", "réponse", 120*time.Millisecond, "reçu", "240.0 Mo")
	slog.New(s.Logs).Info("ménage sur Debrid-Link", "retraits confirmés", 12)
	slog.New(s.Logs).Warn("import bloqué conservé", "app", "Chez Paul", "err", errors.New("Chez Paul n’a pas confirmé la demande d’import"))
	h, out := s.Handler(), ""
	for range 100 { // the account is read in the background
		if out = diagnose(t, s, h); strings.Contains(out, "badToken") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	for _, shown := range []string{"Debrid-Link : clé API invalide ou expirée, badToken", "radarr 1 : version 5.1.2.3, client enregistré", "sonarr 2 : clé API refusée", "lidarr 3 : clé API refusée", "application 4 : ", "err=incomplète", "import bloqué conservé app=radarr 1 err=n’a pas confirmé", "Refus d’un import bloqué (minutes, 0 jamais) : 90",
		"Taille minimale d’une vidéo (Mo, 0 sans) : 50", "Extensions permises (0 toutes) : 2", "Récupération des ajouts faits sur le débrideur : oui", "service=Debrid-Link err=connection refused", "retraits confirmés=12", "débit=48.2 Mo/s réponse=120ms reçu=240.0 Mo", "aria2 : ne répond pas", "app=sonarr 2", "Alertes vers : discord"} {
		if !strings.Contains(out, shown) {
			t.Errorf("%q is missing", shown)
		}
	}
	if strings.Contains(strings.ToLower(out), "paul") || strings.Contains(out, "webhooks") || strings.Contains(out, "127.0.0.1") {
		t.Error("a name or an address is in the diagnostic")
	}
	if t.Failed() {
		t.Log(out)
	}
}
