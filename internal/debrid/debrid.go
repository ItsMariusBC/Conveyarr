// Package debrid holds what the engine expects from a seedbox service.
package debrid

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

// Client is one account of a seedbox service. It is safe for concurrent use.
type Client interface {
	ID() string       // in the settings
	Name() string     // for the user
	Endpoint() string // API root, part of the saved account

	// WithKey pins all calls to one key, keeping the same account's rate limits.
	WithKey(key string) Client
	// ForAccount starts without any rate limit.
	ForAccount(key string) Client
	// TrackBlocks restores the account's rate limits before the first call.
	TrackBlocks(blocks map[string]time.Time, save func(map[string]time.Time))

	Account(ctx context.Context) (Account, error)
	// Limits returns the usage counters by name, if the service has any. It
	// fails when the key does not give access to the seedbox.
	Limits(ctx context.Context) (map[string]Limit, error)
	// A refused addition with a nonempty ID still needs to be removed.
	Add(ctx context.Context, r Request) (Torrent, error)
	// List returns full details of the given torrents, by the ID asked for.
	List(ctx context.Context, ids []string) (map[string]Torrent, error)
	// Activity is a lighter List.
	Activity(ctx context.Context, ids []string) (map[string]Activity, error)
	// Seedbox returns the info hash of every torrent of the account, by ID.
	Seedbox(ctx context.Context) (map[string]string, error)
	// Link turns the URL of a File into one that aria2 can download now.
	Link(ctx context.Context, url string) (string, error)
	// Remove returns only the IDs explicitly confirmed by the service.
	Remove(ctx context.Context, ids ...string) ([]string, error)

	// Torrents returns every torrent of the account. Its files may be missing.
	Torrents(ctx context.Context) ([]Torrent, error)
	// Actions lists the controls available for this service.
	Actions() []string
	// Do runs Reannounce, Resume, Start or Stop.
	Do(ctx context.Context, id, action string) error
	Edit(ctx context.Context, id string, e Edit) error
	// Choose starts a torrent added with Wait, without the unwanted files.
	Choose(ctx context.Context, id string, unwanted []string) error
	// Export returns the .torrent file.
	Export(ctx context.Context, id string) ([]byte, error)
	// Zip returns a link to all the files, or "" while the service prepares it.
	Zip(ctx context.Context, id string) (string, error)
	Stats(ctx context.Context) (Stats, error)
}

// CacheChecker is a service that tells which torrents it already has without
// adding them. The answer has an entry per hash it is sure about.
type CacheChecker interface {
	Cached(ctx context.Context, hashes []string) (map[string]bool, error)
}

// The values of Actions. Every service can remove a torrent and give links.
const (
	Reannounce   = "reannounce" // asks the trackers for peers
	Resume       = "resume"     // a paused torrent
	Start        = "start"      // a queued torrent
	Stop         = "stop"       // the sharing, the torrent stays
	ActionEdit   = "edit"
	ActionChoose = "choose"
	ActionExport = "export"
	ActionShare  = "share" // can seed after completion
)

// ErrUnsupported is the answer to an action that is not in Actions.
var ErrUnsupported = errors.New("ce service ne propose pas cette action")

// Edit holds the changes to a torrent, nil for what stays.
type Edit struct {
	Name      *string   `json:"name"`
	Tags      *[]string `json:"tags"`
	Protected *bool     `json:"protected"` // never expires
}

// Stats sums up the account since its creation.
type Stats struct {
	Torrents          int64   `json:"torrents"`
	Downloaded        int64   `json:"downloaded"`
	Uploaded          int64   `json:"uploaded,omitempty"`
	Ratio             float64 `json:"ratio,omitempty"`
	PrivateDownloaded int64   `json:"privateDownloaded,omitempty"`
	PrivateUploaded   int64   `json:"privateUploaded,omitempty"`
}

// Torrent status values, those of Debrid-Link.
const (
	StatusPaused      = 0
	StatusQueued      = 1
	StatusVerifying   = 2
	StatusDownloading = 4
	StatusSeeding     = 8
	StatusFinished    = 100
)

// Error is an API error. Code is one of Debrid-Link's when it has an
// equivalent.
type Error struct {
	Service string
	Code    string
	Message string
	Status  int
	// RetryAt is set when the client refuses to call because the API asked it
	// to slow down.
	RetryAt time.Time
}

func (e *Error) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("%s : %s (%s)", e.Service, e.Message, e.Code)
	}
	return e.Service + " : " + e.Code
}

// Code returns the API error code of err, or "".
func Code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// French explains the error codes.
var French = map[string]string{
	"badToken":           "clé API invalide ou expirée",
	"access_denied":      "la clé API n'a pas les droits nécessaires",
	"floodDetected":      "trop de requêtes, l'API demande de patienter",
	"unverifiedEmail":    "adresse e-mail du compte non vérifiée",
	"infringingFile":     "fichier indisponible pour raisons légales",
	"notAddTorrent":      "le torrent n'a pas pu être ajouté",
	"torrentTooBig":      "torrent trop gros ou contenant trop de fichiers",
	"maxTorrent":         "nombre maximum de nouveaux torrents atteint",
	"badTorrentFile":     "fichier .torrent invalide",
	"maxTransfer":        "limite de transferts simultanés atteinte",
	"badArguments":       "paramètre manquant ou invalide",
	"badId":              "identifiant inconnu",
	"internalError":      "erreur interne, réessai plus tard",
	"server_error":       "erreur serveur, réessai plus tard",
	"freeServerOverload": "serveurs gratuits surchargés",
	"maxData":            "limite de données quotidienne atteinte",
}

// Blocks remembers until when each endpoint asked to be left alone.
type Blocks struct {
	mu    sync.Mutex
	until map[string]time.Time
	save  func(map[string]time.Time)
}

// NewBlocks returns an empty set.
func NewBlocks() *Blocks { return &Blocks{until: map[string]time.Time{}} }

// TrackBlocks restores saved blocks and reports the next ones.
func (b *Blocks) TrackBlocks(blocks map[string]time.Time, save func(map[string]time.Time)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.until, b.save = blocks, save
}

// ResetBlocks forgets every block.
func (b *Blocks) ResetBlocks() {
	b.mu.Lock()
	defer b.mu.Unlock()
	clear(b.until)
	if b.save != nil {
		b.save(b.until)
	}
}

// Until returns when the endpoint may be called again.
func (b *Blocks) Until(endpoint string) time.Time {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.until[endpoint]
}

// Block never shortens a block in place. It returns the one that applies.
func (b *Blocks) Block(endpoint string, at time.Time) time.Time {
	b.mu.Lock()
	defer b.mu.Unlock()
	if until := b.until[endpoint]; until.After(at) {
		return until
	}
	b.until[endpoint] = at
	if b.save != nil {
		b.save(b.until)
	}
	return at
}

// RetryAfter reads the header of the same name.
func RetryAfter(value string, unknown time.Duration) time.Time {
	if seconds, err := strconv.ParseUint(value, 10, 32); err == nil {
		return time.Now().Add(time.Duration(seconds) * time.Second)
	}
	if at, err := http.ParseTime(value); err == nil {
		return at
	}
	return time.Now().Add(unknown)
}

// Send returns the whole response. Its errors never show the URL, which may
// hold a key.
func Send(c *http.Client, service string, req *http.Request) (*http.Response, []byte, error) {
	res, err := c.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("%s injoignable : %w", service, stripURL(err))
	}
	defer res.Body.Close()
	const maxBody = 64 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if len(raw) > maxBody {
		return nil, nil, &Error{Service: service, Code: "tooLarge", Message: "réponse trop volumineuse"}
	}
	if err != nil {
		return nil, nil, fmt.Errorf("réponse %s interrompue : %w", service, stripURL(err))
	}
	return res, raw, nil
}

func stripURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// Account is the owner of the key.
type Account struct {
	ID            string `json:"-"` // for the services that have one
	Username      string `json:"username"`
	Registered    string `json:"registerDate"`
	AccountType   int    `json:"accountType"`
	PremiumLeft   int64  `json:"premiumLeft"`
	CooldownUntil int64  `json:"-"` // Unix time, while new downloads are on hold
}

// Identity recognizes the account behind another key.
func (a Account) Identity() string {
	if a.ID != "" || a.Username == "" {
		return a.ID
	}
	return a.Username + "\x00" + a.Registered
}

// Limit is a usage counter.
type Limit struct {
	Current float64 `json:"current"`
	Value   float64 `json:"value"`
}

// Request describes a download to add. It has a Magnet, a File or a link.
type Request struct {
	Hash     string
	Name     string
	Magnet   string
	Link     string
	Password string
	File     []byte
	// CachedOnly refuses the torrent if the service does not have it yet.
	CachedOnly bool
	// Present is the inventory taken just before adding, if known.
	Present map[string]string
	// Seed asks to share it, whatever the account's settings say.
	Seed bool
	// NoSeed asks not to.
	NoSeed bool
	// Wait holds the download until Choose, if the service can.
	Wait bool
	// NoQueue refuses the torrent, with maxTransfer, rather than let it wait for
	// a place on the service.
	NoQueue bool
}

// File is a file of a remote torrent. Path keeps the torrent's folders.
type File struct {
	ID      string
	Path    string
	Size    int64
	Percent float64
	URL     string
}

// Node is a file or a folder of a remote torrent.
type Node struct {
	Type    string  `json:"type"`
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Size    int64   `json:"size"`
	URL     string  `json:"downloadUrl"`
	Percent float64 `json:"downloadPercent"`
	Index   *int    `json:"i"`
	Files   []Node  `json:"files"`
}

// Torrent is a torrent of the remote seedbox.
type Torrent struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Created     int64   `json:"created"`
	Hash        string  `json:"hashString"`
	ErrorCode   int     `json:"error"`
	ErrorString string  `json:"errorString"`
	Status      int     `json:"status"`
	Percent     float64 `json:"downloadPercent"`
	Speed       int64   `json:"downloadSpeed"`
	Peers       int     `json:"peersConnected"`
	TotalSize   int64   `json:"totalSize"`
	IsZip       bool    `json:"isZip"`
	SrvMaint    bool    `json:"srvMaint"`
	Nodes       []Node  `json:"files"`

	UpSpeed int64   `json:"uploadSpeed"`
	Ratio   float64 `json:"uploadRatio"`
	Waiting bool    `json:"wait"` // for its files to be chosen

	Expired    bool `json:"-"` // the hoster needs to regenerate the direct link
	Reselected bool `json:"-"` // already retried after an archive

	// Add found a transfer that may not have appeared in the previous list.
	Existing bool `json:"-"`

	// Not all services tell the rest.
	Failed         bool     `json:"-"`
	Cached         bool     `json:"-"` // from other users, so there is nothing to share
	Uploaded       int64    `json:"-"`
	Seeds          int      `json:"-"` // Peers includes them
	Expires        int64    `json:"-"`
	Private        bool     `json:"-"`
	Protected      bool     `json:"-"`
	Tags           []string `json:"-"`
	Magnet         string   `json:"-"`
	Tracker        string   `json:"-"`
	TrackerMessage string   `json:"-"`
}

// Files flattens the tree and reports whether Activity uses this order.
func (t Torrent) Files() ([]File, bool) {
	var out []File
	var index []int
	var walk func(ns []Node, prefix string)
	walk = func(ns []Node, prefix string) {
		for _, n := range ns {
			p := n.Name
			if prefix != "" {
				p = prefix + "/" + n.Name
			}
			if n.Type == "folder" {
				walk(n.Files, p)
				continue
			}
			i := -1
			if n.Index != nil {
				i = *n.Index
			}
			out = append(out, File{ID: n.ID, Path: p, Size: n.Size, Percent: n.Percent, URL: n.URL})
			index = append(index, i)
		}
	}
	walk(t.Nodes, "")
	sorted := make([]File, len(out))
	seen := make([]bool, len(out))
	for k, i := range index {
		if i < 0 || i >= len(out) || seen[i] {
			return out, false
		}
		sorted[i], seen[i] = out[k], true
	}
	return sorted, true
}

// Activity is the state of a torrent without its files.
type Activity struct {
	Status  int       `json:"status"`
	Percent float64   `json:"downloadPercent"`
	Speed   int64     `json:"downloadSpeed"`
	Peers   int       `json:"peersConnected"`
	Size    int64     `json:"size"`
	Files   []float64 `json:"files"` // percentages, in the order of Torrent.Files
}
