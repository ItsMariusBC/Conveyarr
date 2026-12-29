package engine

import (
	"maps"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

// Phase is a step on the way from the magnet to Radarr/Sonarr.
type Phase string

// The phases, in order.
const (
	Pending Phase = "pending" // not accepted by the seedbox yet
	Remote  Phase = "remote"  // the seedbox is downloading
	Local   Phase = "local"   // aria2 is downloading
	Done    Phase = "done"    // ready for import
	Failed  Phase = "failed"
)

// Kinds of failure.
const (
	FailSubmission = "submission" // no evidence against this release
	FailRejected   = "rejected"   // the seedbox refuses this torrent for good
	FailStalled    = "stalled"    // nobody shares it
	FailNoFiles    = "nofiles"    // only junk inside
	FailExcluded   = "excluded"   // the user's settings drop every media file
	FailGone       = "gone"       // deleted from the seedbox
	FailLocal      = "local"      // download or disk problem on this side
)

// badRelease reports whether another release could succeed.
func badRelease(kind string) bool {
	return kind == FailRejected || kind == FailStalled || kind == FailNoFiles
}

// File is one file of a torrent.
type File struct {
	Link     string  `json:"link,omitempty"` // absolute target on the read-only mount
	Strm     string  `json:"strm,omitempty"`
	StrmSize int64   `json:"strmSize,omitempty"`
	ID       string  `json:"id"`
	Path     string  `json:"path"`
	Size     int64   `json:"size"`
	Percent  float64 `json:"percent"` // on the seedbox
	Skip     bool    `json:"skip"`
	Done     bool    `json:"done"`
	// Completed is the number of bytes on this side. aria2 knows better, this
	// only fills the gap after a restart.
	Completed int64 `json:"completed,omitempty"`

	// What Conveyarr wrote: its stamp, or partial while it grows. Empty when the
	// file may be someone else's.
	SourceID string `json:"sourceId,omitempty"` // in the incomplete folder
	FinalID  string `json:"finalId,omitempty"`  // in the final one
	GID      string `json:"gid,omitempty"`

	received    string // stamp pending a fresh size from the seedbox
	sizeRetried bool
	badLength   bool // the control file has a wrong length and no progress
	ariaState   string
	pauseTries  int
	url         string
	empty       bool // confirmed by the total size of the torrent
	speed       int64
	conns       int
	retries     int
	next        time.Time
	resumed     bool // its next progress starts before this process
}

func (f *File) ready() bool { return !f.Skip && !f.Done && (f.empty || f.Percent >= 100) }

// Item is a transfer handled by Conveyarr.
type Item struct {
	KeepID        string    `json:"keepId,omitempty"`
	KeepRequested time.Time `json:"keepRequested,omitzero"`
	Plex          bool      `json:"plex,omitempty"`
	StreamID      string    `json:"streamId,omitempty"`

	Link       string `json:"link,omitempty"`
	Password   string `json:"password,omitempty"`
	Source     string `json:"source,omitempty"`     // empty for torrents, including older databases
	RemoteHash string `json:"remoteHash,omitempty"` // TorBox identifies NZBs independently

	Hash     string    `json:"hash"`
	HashV2   string    `json:"hashV2,omitempty"`
	Name     string    `json:"name"`
	Category string    `json:"category"`
	Manual   bool      `json:"manual,omitempty"` // added outside the download client APIs
	Tags     []string  `json:"tags,omitempty"`
	Magnet   string    `json:"magnet,omitempty"`
	Private  bool      `json:"private,omitempty"`
	Phase    Phase     `json:"phase"`
	Paused   bool      `json:"paused,omitempty"`
	Priority int64     `json:"priority"` // lower goes first
	AddedAt  time.Time `json:"addedAt"`

	AppID     string    `json:"appId,omitempty"`
	RetriedAt time.Time `json:"retriedAt,omitzero"`

	Account       string        `json:"account,omitempty"`
	Submitting    bool          `json:"submitting,omitempty"`
	RemoteID      string        `json:"remoteId,omitempty"`
	FromAccount   bool          `json:"fromAccount,omitempty"` // follow this ID without submitting a magnet
	Owned         bool          `json:"owned,omitempty"`       // Conveyarr added it to the seedbox
	Cached        bool          `json:"cached,omitempty"`      // the seedbox already had it
	Incomplete    bool          `json:"incomplete,omitempty"`  // waiting for the rest of the file list
	RemotePercent float64       `json:"remotePercent"`
	Idle          time.Duration `json:"idle,omitempty"`
	Resubmits     int           `json:"resubmits,omitempty"`
	SeedMinutes   int           `json:"seedMinutes,omitempty"`
	KeepUntil     time.Time     `json:"keepUntil,omitzero"`
	Plan          Plan          `json:"plan,omitzero"`
	Want          string        `json:"want,omitempty"`       // the only service to use
	Tried         []string      `json:"tried,omitempty"`      // services already left during this attempt
	Choosing      bool          `json:"choosing,omitempty"`   // until the user has chosen the files
	Waiting       bool          `json:"waiting,omitempty"`    // the seedbox waits for that choice too
	Reselected    bool          `json:"reselected,omitempty"` // already retried after an archive
	Wanted        []string      `json:"wanted,omitempty"`     // the paths chosen, if any
	RemoteDoneAt  time.Time     `json:"remoteDoneAt,omitzero"`
	LocalStartAt  time.Time     `json:"localStartAt,omitzero"`
	DoneAt        time.Time     `json:"doneAt,omitzero"`

	TotalSize int64   `json:"totalSize"`
	Files     []*File `json:"files,omitempty"`
	SavePath  string  `json:"savePath,omitempty"` // set once moved to its final place
	Folder    string  `json:"folder,omitempty"`
	SaveDir   string  `json:"saveDir,omitempty"` // relative to the download root
	Stage     string  `json:"stage,omitempty"`
	FolderID  string  `json:"folderId,omitempty"`
	PartDir   string  `json:"partDir,omitempty"`
	PartID    string  `json:"partId,omitempty"`

	Stopping []string `json:"stopping,omitempty"` // wait for aria2 before reusing paths
	Removing *bool    `json:"removing,omitempty"` // pending deletion, value is deleteFiles

	Error     string    `json:"error,omitempty"`
	ErrorKind string    `json:"errorKind,omitempty"`
	BlockedAt time.Time `json:"blockedAt,omitzero"`
	Reported  bool      `json:"reported,omitempty"` // Radarr/Sonarr know about the failure
	Imported  bool      `json:"imported,omitempty"`

	diskMu       sync.Mutex // publication and removal of this item
	lost         bool       // no file left at startup, ask the application why
	notice       string     // why it waits
	remoteStatus int
	remoteSpeed  int64
	peers        int
	maint        bool
	unordered    bool             // file indexes cannot be used with /activity
	confirming   map[string]int64 // previous file sizes if the total disagrees
	advancedAt   time.Time        // last remote progress
	missing      int
	observedAt   time.Time
	attempts     int       // failed submissions
	noURLSince   time.Time // finished on the seedbox, but without a link
	nextTry      time.Time
	adding       chan struct{} // closed when the first Add has its answer
	addErr       error
	busy         bool     // a goroutine is submitting or finalizing it
	sending      *seedbox // the account of the submission in progress
	canResolve   bool
	arrState     string
	arrReasons   []string
	arrCheckedAt time.Time
	arrError     string
	counted      bool // this failure is in the statistics
}

func (it *Item) attemptStart() time.Time {
	if !it.RetriedAt.IsZero() {
		return it.RetriedAt
	}
	return it.AddedAt
}

func (it *Item) stopFile(f *File) {
	if f.GID != "" {
		it.Stopping = append(it.Stopping, f.GID)
		f.GID, f.speed, f.conns = "", 0, 0
	}
}

func (it *Item) setFailed(kind, msg string) {
	for _, f := range it.Files {
		it.stopFile(f)
	}
	it.Phase, it.ErrorKind, it.Error = Failed, kind, msg
	it.notice, it.attempts, it.Reported = "", 0, false
}

// size returns the bytes to download and those already here.
func (it *Item) size() (total, have int64) {
	for _, f := range it.Files {
		if f.Skip {
			continue
		}
		total += f.Size
		if f.Done {
			have += f.Size
		} else {
			have += min(f.Completed, f.Size)
		}
	}
	if len(it.Files) == 0 {
		total = it.TotalSize
	}
	return total, have
}

func (it *Item) remoteReady() bool {
	for _, f := range it.Files {
		if !f.Skip && !f.Done && !f.ready() {
			return false
		}
	}
	return !it.Incomplete && !it.Choosing && len(it.Files) > 0
}

// stuck reports whether the seedbox has not delivered what it announced: a
// ready file without its link, or a finished torrent whose files are not ready.
func (it *Item) stuck() bool {
	return !it.Choosing && (it.needsURL() || it.Phase == Remote && !it.maint && remoteComplete(it.remoteStatus, it.RemotePercent))
}

func (it *Item) needsURL() bool {
	for _, f := range it.Files {
		if !it.streamVideo(f) && f.ready() && f.url == "" && f.GID == "" && !f.empty {
			return true
		}
	}
	return false
}

// View is a read-only snapshot of an item for the interfaces.
type View struct {
	WebProviders  []string   `json:"webProviders,omitempty"`
	Keeping       bool       `json:"-"`
	Streaming     bool       `json:"streaming,omitempty"`
	Source        string     `json:"source,omitempty"`
	Hash          string     `json:"hash"`
	HashV2        string     `json:"-"`
	Name          string     `json:"name"`
	Category      string     `json:"category"`
	Provider      string     `json:"provider,omitempty"` // the seedbox service that has it
	NeedsSharing  bool       `json:"needsSharing,omitempty"`
	FromAccount   bool       `json:"fromAccount,omitempty"`
	Tags          []string   `json:"tags"`
	Private       bool       `json:"private"`
	Phase         Phase      `json:"phase"`
	Paused        bool       `json:"paused"`
	Cached        bool       `json:"cached"`
	Stalled       bool       `json:"stalled"`
	IdleSeconds   int64      `json:"idleSeconds,omitempty"`
	RemoteWait    string     `json:"remoteWait,omitempty"`
	Priority      int64      `json:"-"`
	Size          int64      `json:"size"`
	Completed     int64      `json:"completed"`
	Progress      float64    `json:"progress"`
	RemotePercent float64    `json:"remotePercent"`
	RemoteSpeed   int64      `json:"remoteSpeed"`
	Peers         int        `json:"peers"`
	Speed         int64      `json:"speed"`
	Conns         int        `json:"conns"`
	ETA           int64      `json:"eta"` // seconds, -1 when unknown
	Error         string     `json:"error"`
	ErrorKind     string     `json:"errorKind"`
	Notice        string     `json:"notice"`
	Imported      bool       `json:"imported"`
	Choosing      bool       `json:"choosing,omitempty"` // waits for ChooseFiles
	AppID         string     `json:"appId,omitempty"`
	CanResolve    bool       `json:"canResolve,omitempty"`
	ArrState      string     `json:"arrState"`
	ArrReasons    []string   `json:"arrReasons"`
	SavePath      string     `json:"savePath"`
	ContentPath   string     `json:"contentPath"`
	AddedAt       int64      `json:"addedAt"`
	DoneAt        int64      `json:"doneAt"`
	RetryAt       int64      `json:"retryAt,omitempty"`
	FileCount     int        `json:"fileCount"`
	Wanted        int        `json:"wanted"`
	Files         []FileView `json:"files,omitempty"`
}

// FileView is a read-only snapshot of a file.
type FileView struct {
	Path      string  `json:"path"`
	Size      int64   `json:"size"`
	Completed int64   `json:"completed"`
	Remote    float64 `json:"remote"`
	Speed     int64   `json:"speed"`
	Skip      bool    `json:"skip"`
	Done      bool    `json:"done"`
}

// Summaries keeps the queue light even for torrents with thousands of files.
func (e *Engine) Summaries() []View {
	e.mu.Lock()
	defer e.mu.Unlock()
	items := slices.SortedFunc(maps.Values(e.items), byPriority)
	out := make([]View, len(items))
	for i, it := range items {
		out[i] = e.itemView(it, false)
	}
	return out
}

func (e *Engine) view(it *Item) View {
	return e.itemView(it, true)
}

func (e *Engine) itemView(it *Item, details bool) View {
	total, have := it.size()
	v := View{
		Keeping:   it.KeepID != "",
		Streaming: it.StreamID != "",
		Source:    it.Source, Hash: it.Hash, HashV2: it.HashV2, Name: it.Name, Category: it.Category, Tags: append([]string{}, it.Tags...),
		Private: it.Private, Phase: it.Phase, Paused: it.Paused, Cached: it.Cached, Priority: it.Priority,
		NeedsSharing: it.Plan.needsSharing(), FromAccount: it.FromAccount,
		Size: total, Completed: have, RemotePercent: it.RemotePercent, RemoteSpeed: it.remoteSpeed, Peers: it.peers,
		Error: it.Error, ErrorKind: it.ErrorKind, Notice: it.notice, Imported: it.Imported,
		CanResolve: it.canResolve && it.arrError == "" && it.Phase == Done && !it.Imported,
		AppID:      it.AppID, ArrState: it.arrState, ArrReasons: append([]string{}, it.arrReasons...),
		AddedAt: it.AddedAt.Unix(), ETA: -1, FileCount: len(it.Files), Choosing: it.Choosing,
	}
	if it.Source == Web {
		for _, b := range e.boxesFor(Web) {
			if hostStatus(b.hosts.domains, webDomain(it.Link)) == debrid.Online {
				v.WebProviders = append(v.WebProviders, b.dl.ID())
			}
		}
	}
	if details {
		v.Files = make([]FileView, 0, len(it.Files))
	}
	if b := e.seedbox(it.Account); b != nil {
		v.Provider = b.dl.ID()
	} else if it.Phase == Pending && e.Service(it.Want) != nil {
		v.Provider = it.Want
	}
	if it.arrError != "" {
		v.ArrState = "unknown"
		v.ArrReasons = append([]string{it.arrError}, v.ArrReasons...)
	}
	if it.Phase == Pending && !it.Paused && !it.nextTry.IsZero() {
		v.RetryAt = it.nextTry.Unix()
	}
	if !it.DoneAt.IsZero() {
		v.DoneAt = it.DoneAt.Unix()
	}
	if it.Paused {
		v.RemoteSpeed, v.Peers = 0, 0
	}
	for _, f := range it.Files {
		if f.GID != "" && f.pauseTries > 1 { // the first try gets a second to work
			v.Paused, v.Notice = !it.Paused, "aria2 n’a pas encore confirmé la reprise"
			if it.Paused {
				v.Notice = "aria2 n’a pas encore confirmé la pause"
			}
		}
		v.Speed += f.speed
		v.Conns += f.conns
		if !f.Skip {
			v.Wanted++
		}
		if !details {
			continue
		}
		if it.Phase == Done {
			f = f.output()
		}
		fv := FileView{Path: f.Path, Size: f.Size, Completed: min(f.Completed, f.Size), Remote: f.Percent, Speed: f.speed, Skip: f.Skip, Done: f.Done}
		if f.Done {
			fv.Completed = f.Size
		}
		v.Files = append(v.Files, fv)
	}

	local := 0.0
	if total > 0 {
		local = float64(have) / float64(total)
	}
	switch {
	case it.Phase == Done:
		v.Progress = 1
	case it.Cached:
		v.Progress = local
	default:
		// Both halves count, otherwise Radarr/Sonarr would show 0 % for the
		// whole time the seedbox works.
		v.Progress = 0.5*it.RemotePercent/100 + 0.5*local
	}
	if it.Phase != Done {
		v.Progress = min(v.Progress, 0.999)
	}
	left := float64(total - have)
	switch {
	case it.Phase == Done:
		v.ETA = 0
	case v.Speed > 0:
		v.ETA = int64(left / float64(v.Speed))
	case it.Phase == Remote && v.RemoteSpeed > 0:
		v.ETA = int64(float64(it.TotalSize) * (1 - it.RemotePercent/100) / float64(it.remoteSpeed))
	}
	if it.Phase == Remote && !it.Paused {
		switch {
		case !it.observedAt.IsZero():
			v.IdleSeconds = int64(it.Idle.Seconds())
			v.Stalled = it.Idle > 2*time.Minute
		case it.advancedAt.IsZero():
			v.RemoteWait = "suivi indisponible"
		case it.remoteStatus == debrid.StatusQueued:
			v.RemoteWait = "en file"
		case it.remoteStatus == debrid.StatusVerifying:
			v.RemoteWait = "vérification"
		case it.remoteStatus == debrid.StatusPaused:
			v.RemoteWait = "en pause"
		default:
			v.RemoteWait = "en attente"
		}
	}

	if it.Phase == Done {
		v.SavePath, v.ContentPath = it.SavePath, filepath.Join(it.SavePath, it.Folder)
	} else {
		v.SavePath = e.categoryPath(it.Category)
		v.ContentPath = filepath.Join(v.SavePath, e.folderName(it))
	}
	return v
}
