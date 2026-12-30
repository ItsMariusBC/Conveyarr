package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/netip"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/ItsMariusBC/Conveyarr/internal/arr"
	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
	"github.com/ItsMariusBC/Conveyarr/internal/engine"
)

// The diagnostic is meant to be posted in public. It only holds what this file
// allows: a new setting, a new detail of the journal or an unknown error is
// hidden until someone adds it here.
const hidden = "[masqué]"

func (s *Server) apiDiagnostic(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	text := s.diagnostic(r.Context(), now)
	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("Content-Disposition", `attachment; filename="conveyarr-diagnostic-`+now.Format("2006-01-02-1504")+`.txt"`)
	h.Set("Cache-Control", "no-store")
	io.WriteString(w, text)
}

func (s *Server) diagnostic(ctx context.Context, now time.Time) string {
	set := s.Engine.Config.Get()
	m := newMask(set, s.Engine.Services())
	var b strings.Builder
	title := func(text string) { fmt.Fprintf(&b, "\n== %s ==\n", text) }
	line := func(label string, v any) {
		if on, ok := v.(bool); ok {
			v = map[bool]string{true: "oui", false: "non"}[on]
		}
		fmt.Fprintf(&b, "%s : %v\n", label, v)
	}
	fmt.Fprintf(&b, "Diagnostic de Conveyarr, %s\nLes clés, les adresses, l’identifiant et les noms de torrents ou de fichiers sont remplacés par %s.\n", now.Format("2006-01-02 15:04:05 -07:00"), hidden)

	title("Version et système")
	line("Conveyarr", s.Version)
	line("Go", runtime.Version())
	line("Système", fmt.Sprintf("%s/%s, %d processeurs", runtime.GOOS, runtime.GOARCH, runtime.NumCPU()))
	_, err := os.Stat("/.dockerenv")
	line("Docker", err == nil)

	title("Réglages")
	var saved []string
	for _, dl := range s.Engine.Services() {
		if set.Debrid(dl.ID()).Key != "" {
			saved = append(saved, dl.Name())
		}
	}
	line("Clés enregistrées", orNone(strings.Join(saved, ", ")))
	line("Débrideurs utilisés ensemble", set.Together)
	line("Usenet", set.UsenetEnabled())
	line("Seulement ce qui est en cache", set.CachedOnly)
	line("Fichiers à la fois", set.MaxConcurrent)
	line("Connexions par fichier", set.Connections)
	line("Taille minimale d’un morceau (Mo)", set.MinSplitMB)
	line("Vitesse maximale (Ko/s, 0 sans limite)", set.LimitKB)
	line("Abandon sans progression (minutes)", set.StallMinutes)
	line("Liste noire automatique", set.AutoBlocklist)
	line("Refus d’un import bloqué (minutes, 0 jamais)", set.BlockedMinutes)
	line("Extraits ignorés", set.SkipSamples)
	line("Extensions exclues", len(set.IgnoreExt))
	line("Extensions permises (0 toutes)", len(set.AllowExt))
	line("Taille minimale d’une vidéo (Mo, 0 sans)", set.MinVideoMB)
	line("Récupération des ajouts faits sur le débrideur", !set.FetchSince.IsZero())
	line("Retrait du débrideur", set.RemoveRemote)
	line("Partage (heures)", set.SeedHours)
	line("Partage des trackers privés (heures)", set.SeedPrivateHours)
	line("Ratio de fin de partage (0 sans)", set.SeedRatio)
	line("Faire de la place", set.MakeRoom)
	to := ""
	if slices.Contains([]string{"discord", "ntfy", "webhook"}, set.AlertTo) {
		to = set.AlertTo
	}
	line("Alertes vers", orNone(to))
	line("Adresse de Conveyarr indiquée", set.PublicURL != "")
	line("Proxy de confiance", s.TrustedProxy != netip.Addr{})
	line("Jeton d’API", set.TokenHash != "")
	line("Connexion OIDC", oidcHost(set) != "")
	line("Recherche des nouvelles versions", set.CheckUpdates)

	title("Services")
	s.diagnoseServices(ctx, set, m, line)

	title("Transferts")
	count, paused := map[engine.Phase]int{}, 0
	for _, v := range s.Engine.Summaries() {
		if v.Paused {
			paused++
		} else {
			count[v.Phase]++
		}
	}
	line("En attente", count[engine.Pending])
	line("Sur le débrideur", count[engine.Remote])
	line("Vers ce serveur", count[engine.Local])
	line("Terminés", count[engine.Done])
	line("En échec", count[engine.Failed])
	line("En pause", paused)

	title("Journal")
	for _, l := range slices.Backward(s.Logs.Lines()) {
		fmt.Fprintf(&b, "%s %-5s %s", time.Unix(l.Time, 0).Format("2006-01-02 15:04:05"), strings.ToUpper(l.Level), m.text(l.Text))
		for _, d := range l.Details {
			fmt.Fprintf(&b, " %s=%s", m.text(d[0]), m.detail(d[0], d[1]))
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func orNone(text string) string {
	if text == "" {
		return "aucun"
	}
	return text
}

func (s *Server) diagnoseServices(ctx context.Context, set engine.Settings, m mask, line func(string, any)) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	status := s.Engine.Status()
	aria := "ne répond pas"
	if status.AriaReady {
		aria = "prêt"
		if v, err := s.Engine.Aria.Version(ctx); err == nil && plainVersion.MatchString(v) {
			aria = "version " + v
		}
	}
	line("aria2", aria)
	line("Place libre (Go)", fmt.Sprintf("%d sur %d", status.DiskFree/1e9, status.DiskTotal/1e9))
	if set.DebridKey != "" {
		for _, dl := range s.Engine.DebridClients() {
			var state []string
			switch a := s.accountStatus(dl); {
			case a == nil:
				state = append(state, "vérification en cours")
			case !a.OK:
				state = append(state, m.reason(a.Error))
			default:
				state = append(state, fmt.Sprintf("connecté, abonnement de type %d, encore %d jours", a.Type, a.Premium))
			}
			for _, st := range status.Debrids {
				if st.ID == dl.ID() && st.Full {
					state = append(state, "à sa limite")
				}
				if st.ID == dl.ID() && st.Error != "" {
					state = append(state, m.reason(st.Error))
				}
			}
			line(dl.Name(), strings.Join(slices.Compact(state), ", "))
		}
	}
	states := make([]string, len(set.Arrs))
	var wg sync.WaitGroup
	for i, inst := range set.Arrs {
		wg.Go(func() {
			version, err := inst.Test(ctx)
			switch {
			case err != nil:
				states[i] = m.reason(err.Error())
			case plainVersion.MatchString(version):
				states[i] = "version " + version
			default:
				states[i] = "version inconnue"
			}
			if inst.ClientID > 0 {
				states[i] += ", client enregistré"
			}
		})
	}
	wg.Wait()
	for i, state := range states {
		line(appLabel(set.Arrs, i), state)
	}
}

// appLabel replaces the name chosen by the user.
func appLabel(apps []arr.Instance, i int) string {
	kind := "application"
	if apps[i].Imports() || apps[i].Kind == arr.Prowlarr {
		kind = apps[i].Kind
	}
	return fmt.Sprintf("%s %d", kind, i+1)
}

var (
	plainVersion = regexp.MustCompile(`^\d{1,9}(\.\d{1,9}){1,3}(-rc\.\d{1,3})?$`)
	// plainWord leaves out what looks like an address, a path, a key or a name of
	// release.
	plainWord = regexp.MustCompile(`^[(«]*((\p{L}{1,20}['’-])*(\p{L}{1,20}|aria2)|aria2\.conf|\.torrent|\d{1,4}|[:;,.!?»–-])?[:;,.!?)»]*$`)

	plainDetails = map[string]*regexp.Regexp{
		"nombre":             regexp.MustCompile(`^\d{1,6}$`),
		"retraits confirmés": regexp.MustCompile(`^\d{1,6}$`),
		"essai":              regexp.MustCompile(`^\d{1,6}$`),
		"en cache":           regexp.MustCompile(`^(true|false)$`),
		"nouvel essai dans":  regexp.MustCompile(`^(\d+h)?(\d+m)?\d+s$`),
		"vitesse moyenne":    regexp.MustCompile(`^\d+\.\d Mo/s$`),
		"débit":              regexp.MustCompile(`^\d+\.\d Mo/s$`),
		"reçu":               regexp.MustCompile(`^\d+\.\d Mo$`),
		"réponse":            regexp.MustCompile(`^[\d.]{1,8}(ms|s)$`),
		"version":            plainVersion,
		"sujet":              regexp.MustCompile(`^(` + strings.Join(engine.AlertKinds(), "|") + `)$`),
	}

	// plainReason finds the known parts of an error, whose rest may hold an
	// address, a path or the answer of another program.
	plainReason = regexp.MustCompile(`HTTP \d{3}\b|status=\d{3}\b|erreur aria2 \d+|exit status \d+|` + alternatives(slices.Concat(
		slices.Sorted(maps.Values(debrid.French)), slices.Sorted(maps.Keys(debrid.French)), []string{
			"connection refused", "connection reset by peer", "broken pipe", "no such host", "no route to host", "network is unreachable",
			"i/o timeout", "context deadline exceeded", "context canceled", "TLS handshake timeout", "x509: certificate", "unexpected EOF", "EOF",
			"no space left on device", "disk quota exceeded", "permission denied", "read-only file system", "no such file or directory",
			"file exists", "invalid cross-device link", "input/output error", "too many open files", "unsupported protocol scheme",
			"injoignable", "réponse interrompue", "réponse inattendue", "incomplète", "import incomplet", "sans identifiant", "aucun fichier disponible", "illisible", "adresse invalide",
			"clé API refusée", "redirige vers une autre page", "aucune API", "la réponse n'est pas celle d'une API",
			"aucune progression", "a disparu de", "ne fournit pas de lien", "ne fournit aucun fichier", "aucune vidéo", "excluent tous les fichiers",
			"alreadyAdded", "n’a pas confirmé", "ne trouve aucun fichier à importer", "impossible d’associer", "impossible de retrouver", "active la recherche automatique",
			"fichiers absents", "plus disponible sur le compte", "fichier existant conservé", "dossier remplacé", "source modifiée",
		})))
	// serviceCode is the end of an error of a service whose code has no French
	// explanation.
	serviceCode = regexp.MustCompile(`[(: ]([A-Z]+(?:_[A-Z]+)+)\)?$`)
)

func alternatives(texts []string) string {
	for i, t := range texts {
		texts[i] = regexp.QuoteMeta(t)
	}
	return strings.Join(texts, "|")
}

// mask filters the journal, whose lines come from the whole program.
type mask struct {
	words    map[string]bool // of every text of the settings, whatever it is
	apps     map[string]string
	services []string
}

func newMask(set engine.Settings, services []debrid.Client) mask {
	m := mask{words: map[string]bool{}, apps: map[string]string{}}
	raw, _ := json.Marshal(set)
	var all any
	_ = json.Unmarshal(raw, &all)
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			for _, w := range words(v) {
				m.words[w] = true
			}
		case []any:
			for _, e := range v {
				walk(e)
			}
		case map[string]any:
			for k, e := range v {
				walk(k)
				walk(e)
			}
		}
	}
	walk(all)
	for i, a := range set.Arrs {
		m.apps[a.Name] = appLabel(set.Arrs, i)
	}
	for _, dl := range services {
		m.services = append(m.services, dl.Name())
	}
	return m
}

// words leaves out the short ones, which an address shares with any sentence.
func words(text string) []string {
	return slices.DeleteFunc(strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }), func(w string) bool { return len(w) < 4 })
}

func (m mask) text(text string) string {
	parts := strings.Fields(text)
	for i, p := range parts {
		if !plainWord.MatchString(p) || slices.ContainsFunc(words(p), func(w string) bool { return m.words[w] }) {
			parts[i] = hidden
		}
	}
	return strings.Join(parts, " ")
}

func (m mask) detail(key, value string) string {
	switch key {
	case "err", "raison", "sortie":
		return m.reason(value)
	case "app":
		if label := m.apps[value]; label != "" {
			return label
		}
	case "service":
		if slices.Contains(m.services, value) {
			return value
		}
	default:
		if plain := plainDetails[key]; plain != nil && plain.MatchString(value) {
			return value
		}
	}
	return hidden
}

func (m mask) reason(text string) string {
	var known []string
	for _, part := range plainReason.FindAllString(text, -1) {
		if !slices.Contains(known, part) {
			known = append(known, part)
		}
	}
	if code := serviceCode.FindStringSubmatch(text); code != nil && slices.ContainsFunc(m.services, func(name string) bool { return strings.HasPrefix(text, name+" : ") }) {
		known = append(known, code[1])
	}
	if known == nil {
		return hidden
	}
	return strings.Join(known, ", ")
}
