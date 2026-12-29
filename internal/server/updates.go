package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const latestRelease = "https://api.github.com/repos/ItsMariusBC/Conveyarr/releases/latest"

// lastRelease is saved, so that a restart does not ask GitHub again.
type lastRelease struct {
	CheckedAt time.Time `json:"checkedAt"`
	Version   string    `json:"version"`
}

var releaseTag = regexp.MustCompile(`^v?(\d{1,9})\.(\d{1,9})\.(\d{1,9})(-[0-9A-Za-z.-]+)?$`)

// newer is false for anything that is not a published version.
func newer(latest, running string) bool {
	a, b := releaseTag.FindStringSubmatch(latest), releaseTag.FindStringSubmatch(running)
	if a == nil || b == nil {
		return false
	}
	number := func(x, y string) int {
		n, _ := strconv.Atoi(x)
		m, _ := strconv.Atoi(y)
		return n - m
	}
	order := slices.CompareFunc(a[1:4], b[1:4], number)
	return order > 0 || order == 0 && a[4] == "" && b[4] != ""
}

// WatchUpdates asks GitHub for the last stable version, once a day at most.
func (s *Server) WatchUpdates(ctx context.Context) {
	if !releaseTag.MatchString(s.Version) {
		return
	}
	var last lastRelease
	if _, err := s.DB.GetMeta("release", &last); err != nil {
		slog.Debug("dernière version connue illisible", "err", err)
	}
	s.mu.Lock()
	s.release = last
	s.mu.Unlock()
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		if s.Engine.Config.Get().CheckUpdates && time.Since(last.CheckedAt) >= 24*time.Hour {
			version, err := s.askGitHub(ctx)
			if err != nil {
				slog.Debug("recherche d’une nouvelle version impossible", "err", err)
			} else {
				last.Version = version
			}
			last.CheckedAt = time.Now() // even after a failure
			if err := s.DB.PutMeta("release", last); err != nil {
				slog.Debug("dernière version connue non enregistrée", "err", err)
			}
			s.mu.Lock()
			s.release = last
			s.mu.Unlock()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// The request says nothing about the user, not even which version runs.
func (s *Server) askGitHub(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", latestRelease, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Conveyarr") // GitHub requires one
	req.Header.Set("Accept", "application/vnd.github+json")
	res, err := (&http.Client{Transport: s.github}).Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var out struct {
		Tag string `json:"tag_name"`
	}
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", res.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&out); err != nil {
		return "", err
	}
	if !releaseTag.MatchString(out.Tag) {
		return "", errors.New("version inattendue")
	}
	return strings.TrimPrefix(out.Tag, "v"), nil
}

// update returns the version to install, or "".
func (s *Server) update() string {
	s.mu.Lock()
	latest := s.release.Version
	s.mu.Unlock()
	if !s.Engine.Config.Get().CheckUpdates || !newer(latest, s.Version) {
		return ""
	}
	return latest
}
