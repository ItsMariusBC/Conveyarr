package engine

import (
	"crypto/rand"
	"encoding/hex"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/aria2"
	"github.com/ItsMariusBC/Conveyarr/internal/arr"
	"github.com/ItsMariusBC/Conveyarr/internal/store"
)

// Settings is everything the user can configure in the interface.
type Settings struct {
	// Provider is the seedbox service in use, with its key, scope and account.
	Provider      string `json:"provider"`
	DebridKey     string `json:"debridKey"`
	DebridScope   string `json:"debridScope,omitempty"`
	DebridAccount string `json:"debridAccount,omitempty"`
	// OtherDebrids keeps the access to the other services.
	OtherDebrids map[string]DebridAccess `json:"otherDebrids,omitempty"`
	// Together uses every service that has a key.
	Together bool   `json:"together,omitempty"`
	Usenet   bool   `json:"usenet,omitempty"`
	SABKey   string `json:"sabKey,omitempty"`
	// CachedOnly refuses torrents that the seedbox does not already have.
	CachedOnly bool `json:"cachedOnly"`
	// RemoveRemote deletes the torrents Conveyarr added from the seedbox once
	// they are deleted here.
	RemoveRemote bool `json:"removeRemote"`
	// SeedHours delays that deletion after the download on the seedbox.
	SeedHours int `json:"seedHours"`
	// SeedPrivateHours does so for the torrents of private trackers, which ban
	// those who stop sharing too early.
	SeedPrivateHours int `json:"seedPrivateHours"`
	// SeedRatio ends the sharing sooner, once it is reached. 0 for never.
	SeedRatio float64 `json:"seedRatio,omitempty"`
	// MakeRoom ends the sharing of the best ratio when a transfer waits for a
	// place on a full account.
	MakeRoom bool `json:"makeRoom,omitempty"`
	// AutoBlocklist tells Radarr/Sonarr that a release is bad so that they
	// search for another one.
	AutoBlocklist  bool `json:"autoBlocklist"`
	BlockedMinutes int  `json:"blockedMinutes,omitempty"`
	StallMinutes   int  `json:"stallMinutes"`

	MaxConcurrent int `json:"maxConcurrent"`
	Connections   int `json:"connections"`
	MinSplitMB    int `json:"minSplitMB"`
	LimitKB       int `json:"limitKB"`

	// FetchSince is zero while new account downloads stay on the service.
	FetchSince    time.Time `json:"fetchSince,omitzero"`
	FetchCategory string    `json:"fetchCategory,omitempty"`

	MinVideoMB  int      `json:"minVideoMB"`
	AllowExt    []string `json:"allowExt"`
	IgnoreExt   []string `json:"ignoreExt"`
	SkipSamples bool     `json:"skipSamples"`

	AlertShared       bool `json:"alertShared"`
	AlertExpiry       bool `json:"alertExpiry"`
	AlertFull         bool `json:"alertFull"`
	AlertSubscription bool `json:"alertSubscription"`
	// AlertTo is the kind of service that also receives them, if any. AlertURL
	// is a secret: it lets anyone write there.
	AlertTo  string `json:"alertTo,omitempty"`
	AlertURL string `json:"alertURL,omitempty"`
	// AlertSend is what this service receives, nil until the user has chosen.
	AlertSend []string `json:"alertSend"`
	// What these alerts contain. There is no poster without the names.
	AlertNames   bool `json:"alertNames"`
	AlertDetails bool `json:"alertDetails"`
	AlertPoster  bool `json:"alertPoster"`

	Arrs        []arr.Instance `json:"arrs"`
	WebDAVUser  string         `json:"webdavUser,omitempty"`
	WebDAVHash  string         `json:"webdavHash,omitempty"`
	WebDAVMount string         `json:"webdavMount,omitempty"`
	StreamURL   string         `json:"streamURL,omitempty"`
	PublicURL   string         `json:"publicURL"`

	Username        string           `json:"username"`
	PasswordHash    string           `json:"passwordHash"`
	SessionSecret   string           `json:"sessionSecret"`
	RevokedSessions map[string]int64 `json:"revokedSessions,omitempty"`
	// ClientUser and ClientPass are the credentials given to the *arr apps, so
	// that the user's own password never leaves Conveyarr.
	ClientUser string `json:"clientUser"`
	ClientPass string `json:"clientPass"`
	// TokenHash recognizes the token of the dashboards, if there is one.
	TokenHash string `json:"tokenHash,omitempty"`
	// OIDC is the identity provider that also opens the interface.
	OIDC OIDC `json:"oidc,omitzero"`
	// CheckUpdates asks GitHub for the last version, once a day.
	CheckUpdates bool `json:"checkUpdates"`
}

// OIDC is the access to an identity provider. Only the account of Subject, once
// linked, can log in with it.
type OIDC struct {
	Issuer       string `json:"issuer"`
	ClientID     string `json:"clientID"`
	ClientSecret string `json:"clientSecret,omitempty"`
	Subject      string `json:"subject,omitempty"`
	Name         string `json:"name,omitempty"`
}

// DebridAccess is what Conveyarr remembers of a seedbox service.
type DebridAccess struct {
	Key     string `json:"key"`
	Scope   string `json:"scope"`
	Account string `json:"account,omitempty"`
}

// Debrid returns the access saved for a service.
func (s Settings) Debrid(provider string) DebridAccess {
	if provider == s.Provider {
		return DebridAccess{s.DebridKey, s.DebridScope, s.DebridAccount}
	}
	return s.OtherDebrids[provider]
}

func defaults() Settings {
	return Settings{
		RemoveRemote: true,

		SeedHours:        72,
		SeedPrivateHours: 72,

		AutoBlocklist: true,
		StallMinutes:  60,
		MaxConcurrent: 4,
		Connections:   8,
		MinSplitMB:    4,
		IgnoreExt:     []string{"exe", "lnk", "url", "bat", "cmd", "scr", "msi", "ps1", "vbs", "txt", "html", "htm"},
		SkipSamples:   true,

		AlertShared:       true,
		AlertExpiry:       true,
		AlertFull:         true,
		AlertSubscription: true,
		AlertNames:        true,
		AlertDetails:      true,
		AlertPoster:       true,

		ClientUser: "conveyarr",

		CheckUpdates: true,
	}
}

// RandomToken returns n random bytes in hex.
func RandomToken(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func clamp(v, lo, hi int) int { return max(lo, min(v, hi)) }

func extensions(values []string) []string {
	var ext []string
	for _, e := range values {
		if e = strings.ToLower(strings.Trim(strings.TrimSpace(e), ".*")); e != "" {
			ext = append(ext, e)
		}
	}
	return ext
}

func (s *Settings) normalize() {
	if s.Provider == "" {
		s.Provider = "debridlink" // the only service of the first versions
	}
	s.DebridKey = strings.TrimSpace(s.DebridKey)
	if s.DebridScope == "" {
		s.DebridScope = RandomToken(16)
	}
	s.MaxConcurrent = clamp(s.MaxConcurrent, 1, 20)
	s.Connections = clamp(s.Connections, 1, 16) // 16 is aria2's own limit
	s.MinSplitMB = clamp(s.MinSplitMB, 1, 1024)
	s.LimitKB = max(0, s.LimitKB)
	s.BlockedMinutes = clamp(s.BlockedMinutes, 0, 7*24*60)
	s.StallMinutes = clamp(s.StallMinutes, 0, 7*24*60)
	s.SeedHours = clamp(s.SeedHours, 0, 60*24)
	s.SeedPrivateHours = clamp(s.SeedPrivateHours, 0, 60*24)
	s.SeedRatio = round(max(0, min(s.SeedRatio, 1000)))
	s.MinVideoMB = max(0, s.MinVideoMB)
	s.IgnoreExt = extensions(s.IgnoreExt)
	s.AllowExt = extensions(s.AllowExt)
	send := []string{}
	for _, k := range kinds {
		chosen := slices.Contains(s.AlertSend, k.id)
		if s.AlertSend == nil && s.AlertTo != "" {
			chosen = k.id != AlertSubscription && s.wants(k.id) // keep the previous selection
		} else if s.AlertSend == nil {
			chosen = k.usual
		}
		if chosen {
			send = append(send, k.id)
		}
	}
	s.AlertSend = send
	now := time.Now().Unix()
	maps.DeleteFunc(s.RevokedSessions, func(_ string, exp int64) bool { return exp <= now })
	if s.SessionSecret == "" {
		s.SessionSecret = RandomToken(32)
	}
	if s.SABKey == "" {
		s.SABKey = RandomToken(16)
	}
	if s.ClientPass == "" {
		s.ClientPass = RandomToken(16)
	}
}

// Tuning returns the aria2 part of the settings.
func (s Settings) Tuning() aria2.Tuning {
	return aria2.Tuning{MaxConcurrent: s.MaxConcurrent, Connections: s.Connections, MinSplitMB: s.MinSplitMB, LimitKB: s.LimitKB}
}

// InstanceFor returns the Radarr or Sonarr that owns a category.
func (s Settings) InstanceFor(category string) (arr.Instance, bool) {
	for _, i := range s.Arrs {
		if i.Imports() && i.Category == category && category != "" {
			return i, true
		}
	}
	return arr.Instance{}, false
}

// Config holds the live settings.
type Config struct {
	mu sync.RWMutex
	s  Settings
	db *store.Store
}

// LoadConfig reads the settings, or creates them with their defaults.
func LoadConfig(db *store.Store) (*Config, error) {
	c := &Config{s: defaults(), db: db}
	if _, err := db.GetMeta("settings", &c.s); err != nil {
		return nil, err
	}
	c.s.normalize()
	return c, db.PutMeta("settings", c.s)
}

// Get returns a copy of the settings.
func (c *Config) Get() Settings {
	c.mu.RLock()
	defer c.mu.RUnlock()
	s := c.s
	s.RevokedSessions = maps.Clone(s.RevokedSessions)
	s.OtherDebrids = maps.Clone(s.OtherDebrids)
	s.Arrs = append([]arr.Instance(nil), s.Arrs...)
	s.IgnoreExt = slices.Clone(s.IgnoreExt)
	s.AllowExt = slices.Clone(s.AllowExt)
	s.AlertSend = slices.Clone(s.AlertSend)
	return s
}

// Update changes the settings and saves them.
func (c *Config) Update(fn func(*Settings) error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.s
	s.RevokedSessions = maps.Clone(s.RevokedSessions)
	s.OtherDebrids = maps.Clone(s.OtherDebrids)
	s.Arrs = append([]arr.Instance(nil), s.Arrs...)
	if err := fn(&s); err != nil {
		return err
	}
	if s.SessionSecret != c.s.SessionSecret {
		s.RevokedSessions = nil
	}
	s.normalize()
	if err := c.db.PutMeta("settings", s); err != nil {
		return err
	}
	c.s = s
	return nil
}
