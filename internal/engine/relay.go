package engine

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
)

func (e *Engine) streamPath(s *stream, i int) string {
	prefix := "/stream/" + s.ID + "/" + strconv.Itoa(i)
	mac := hmac.New(sha256.New, []byte(e.streamSecret))
	mac.Write([]byte(prefix))
	return prefix + "-" + hex.EncodeToString(mac.Sum(nil)) + strings.ToLower(path.Ext(s.Files[i].Path))
}

// Waiters share a generation, even when the service issues the same URL again.
type directLink struct {
	ready chan struct{}
	url   string
}

func (e *Engine) direct(ctx context.Context, s *stream, i int, expired *directLink) *directLink {
	e.mu.Lock()
	b := e.seedbox(s.Account)
	if b == nil || e.streams[s.ID] != s {
		e.mu.Unlock()
		return nil
	}
	f := &s.Files[i]
	l := f.link
	if l == nil || l == expired {
		l = &directLink{ready: make(chan struct{})}
		f.link = l
		dl, id := b.dl, s.RemoteID
		// The first reader can leave while others still need this link.
		e.wg.Go(func() {
			ctx, cancel := context.WithTimeout(e.ctx, 30*time.Second)
			defer cancel()
			// Refresh both the file list (Debrid-Link) and the download link (TorBox).
			ts, err := dl.List(ctx, []string{id})
			t := ts[id]
			if err == nil && (t.Hash == "" || strings.EqualFold(t.Hash, s.Hash)) {
				files, _ := t.Files()
				for _, remote := range planFiles(files, Settings{}) {
					if remote.Path == f.Path && remote.Size == f.Size && remote.url != "" {
						if link, err := dl.Link(ctx, remote.url); err == nil {
							l.url = link
						}
						break
					}
				}
			}
			e.mu.Lock()
			if l.url == "" && f.link == l {
				f.link = nil
			}
			close(l.ready)
			e.mu.Unlock()
		})
	}
	e.mu.Unlock()
	select {
	case <-l.ready:
		return l
	case <-ctx.Done():
		return nil
	}
}

func byteRange(part string, size int64) (start, end int64, ok bool) {
	if part == "" {
		return 0, size - 1, true
	}
	value, has := strings.CutPrefix(part, "bytes=")
	a, b, dash := strings.Cut(value, "-")
	if !has || !dash {
		return
	}
	if a == "" {
		n, err := strconv.ParseUint(b, 10, 63)
		return max(0, size-int64(n)), size - 1, err == nil && n > 0
	}
	n, err := strconv.ParseUint(a, 10, 63)
	if err != nil || n >= uint64(size) {
		return
	}
	end = size - 1
	if b != "" {
		last, err := strconv.ParseUint(b, 10, 63)
		if err != nil || last < n {
			return 0, 0, false
		}
		end = min(end, int64(last))
	}
	return int64(n), end, true
}

const streamIdle = time.Minute

// ServeStream authenticates only the signed path. No upstream headers or
// errors reach the player, and no player cookies reach the service.
func (e *Engine) ServeStream(w http.ResponseWriter, r *http.Request) {
	id, tail, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/stream/"), "/")
	index, _, _ := strings.Cut(tail, "-")
	i, err := strconv.Atoi(index)
	e.mu.Lock()
	s := e.streams[id]
	e.mu.Unlock()
	if s == nil || err != nil || i < 0 || i >= len(s.Files) || !hmac.Equal([]byte(r.URL.Path), []byte(e.streamPath(s, i))) {
		http.NotFound(w, r)
		return
	}
	e.relay(w, r, s, i)
}

func (s *stream) etag(i int) string {
	return fmt.Sprintf(`"%s-%d"`, s.ID, i)
}

func (e *Engine) relay(w http.ResponseWriter, r *http.Request, s *stream, i int) {
	file := &s.Files[i]
	size := file.Size
	tag := s.etag(i)
	part := r.Header.Get("Range")
	if cond := r.Header.Get("If-Range"); cond != "" && cond != tag {
		part = ""
	}
	h := w.Header()
	h.Set("Accept-Ranges", "bytes")
	h.Set("ETag", tag)
	h.Set("Cache-Control", "private, no-store")
	start, end, ok := byteRange(part, size)
	if !ok {
		h.Set("Content-Range", fmt.Sprintf("bytes */%d", size))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	code := http.StatusOK
	span := fmt.Sprintf("bytes %d-%d/%d", start, end, size)
	if part != "" {
		code = http.StatusPartialContent
	}
	send := func() {
		typ := videoExt[strings.ToLower(path.Ext(file.Path))]
		if typ == "" {
			typ = "application/octet-stream"
		}
		h.Set("Content-Type", typ)
		h.Set("Content-Length", strconv.FormatInt(end-start+1, 10))
		if part != "" {
			h.Set("Content-Range", span)
		}
		w.WriteHeader(code)
	}
	if r.Method == http.MethodHead {
		send()
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	timer := time.AfterFunc(streamIdle, cancel)
	defer timer.Stop()
	var l *directLink
	for range 2 {
		l = e.direct(ctx, s, i, l)
		if l == nil || l.url == "" {
			break
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, l.url, nil)
		if err != nil {
			break
		}
		req.Header.Set("Accept-Encoding", "identity")
		if part != "" {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			break
		}
		status := res.StatusCode
		if status == 401 || status == 403 || status == 404 || status == 410 || strings.HasPrefix(strings.ToLower(res.Header.Get("Content-Type")), "text/html") {
			res.Body.Close()
			continue
		}
		body := bufio.NewReader(res.Body)
		if status == http.StatusOK || status == http.StatusPartialContent && start == 0 {
			// Some expired links return an HTML login page as binary data.
			head, _ := body.Peek(512)
			if strings.HasPrefix(http.DetectContentType(head), "text/html") {
				res.Body.Close()
				continue
			}
		}
		defer res.Body.Close()
		if status != code || part != "" && res.Header.Get("Content-Range") != span || res.ContentLength >= 0 && res.ContentLength != end-start+1 {
			break
		}
		send()
		rc := http.NewResponseController(w)
		buf := make([]byte, 32<<10)
		src := io.LimitReader(body, end-start+1)
		for {
			n, err := src.Read(buf)
			if n > 0 {
				timer.Reset(streamIdle)
				rc.SetWriteDeadline(time.Now().Add(streamIdle))
				if _, writeErr := w.Write(buf[:n]); writeErr != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}
	if ctx.Err() == nil {
		e.mu.Lock()
		if file.link == l {
			file.link = nil
		}
		// A missing file warrants a fresh inventory, at most once a minute.
		if b := e.seedbox(s.Account); b != nil && !b.seen.at.IsZero() && time.Since(b.seen.at) > time.Minute {
			b.stale()
			kick(e.kickRemote)
		}
		e.mu.Unlock()
	}
	http.Error(w, "Lecture indisponible sur le débrideur.", http.StatusBadGateway)
}
