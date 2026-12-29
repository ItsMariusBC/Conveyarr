package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// A mount point remains a directory even when rclone is gone. Identify this
// particular registry, including before the first video has been published.
func (e *Engine) mountMarker() string {
	return fmt.Sprintf("%x\n", sha256.Sum256([]byte("webdav:"+e.streamSecret)))
}

func (e *Engine) WebDAVMounted(dir string) bool {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || dir == filepath.Dir(dir) {
		return false
	}
	marker := e.mountMarker()
	st, err := localStat(dir, ".conveyarr")
	if err != nil || !st.Mode().IsRegular() || st.Size() != int64(len(marker)) {
		return false
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false
	}
	defer root.Close()
	f, err := root.Open(".conveyarr")
	if err != nil {
		return false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(len(marker)+1)))
	return err == nil && string(data) == marker
}

func validStreamID(id string) bool {
	return id != "" && id != ".conveyarr" && CleanName(id) == id
}

func (s *stream) davName(i int) string {
	return strconv.Itoa(i) + "-" + CleanName(path.Base(s.Files[i].Path))
}

type davResponse struct {
	Href       string    `xml:"href"`
	Name       string    `xml:"propstat>prop>displayname"`
	Collection *struct{} `xml:"propstat>prop>resourcetype>collection,omitempty"`
	Size       int64     `xml:"propstat>prop>getcontentlength"`
	Modified   string    `xml:"propstat>prop>getlastmodified"`
	ETag       string    `xml:"propstat>prop>getetag,omitempty"`
	Status     string    `xml:"propstat>status"`
}

func davEntry(name string, at time.Time, size int64, tag string) davResponse {
	p := davResponse{Href: (&url.URL{Path: "/webdav/" + name}).EscapedPath(), Name: path.Base(name), Size: size, Modified: at.UTC().Format(http.TimeFormat), ETag: tag, Status: "HTTP/1.1 200 OK"}
	if name == "" || strings.HasSuffix(name, "/") {
		p.Collection = &struct{}{}
	}
	if name == "" {
		p.Name = "Conveyarr"
	}
	return p
}

func davDepth(w http.ResponseWriter, r *http.Request) (bool, bool) {
	depth := r.Header.Get("Depth")
	if depth != "0" && depth != "1" {
		http.Error(w, "Choisis une profondeur de 0 ou 1.", http.StatusForbidden)
		return false, false
	}
	raw, err := io.ReadAll(r.Body)
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return false, false
	}
	// Empty means allprop. Never interpret a DTD or expand entities.
	var request struct {
		XMLName xml.Name `xml:"DAV: propfind"`
	}
	if err != nil || bytes.Contains(raw, []byte("<!")) || bytes.ContainsRune(raw, '&') || len(raw) > 0 && xml.Unmarshal(raw, &request) != nil {
		http.Error(w, "Requête XML illisible.", http.StatusBadRequest)
		return false, false
	}
	return depth == "1", true
}

// Only the immutable title and file index identify a video. No request path
// ever goes to the local filesystem or to the provider.
func (e *Engine) ServeWebDAV(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/webdav"), "/")
	if strings.Contains(strings.ToLower(r.URL.EscapedPath()), "%2f") || strings.Contains(r.URL.Path, "//") {
		http.NotFound(w, r)
		return
	}
	find := r.Method == "PROPFIND"
	var children bool
	if find {
		var ok bool
		children, ok = davDepth(w, r)
		if !ok {
			return
		}
	}
	var result struct {
		XMLName xml.Name      `xml:"DAV: multistatus"`
		Entries []davResponse `xml:"response"`
	}
	add := func(p davResponse) { result.Entries = append(result.Entries, p) }
	epoch := time.Unix(1, 0).UTC()
	marker := e.mountMarker()
	switch name {
	case "":
		if !find {
			http.NotFound(w, r)
			return
		}
		add(davEntry("", epoch, 0, ""))
		if children {
			add(davEntry(".conveyarr", epoch, int64(len(marker)), ""))
			e.mu.Lock()
			for _, s := range e.streams {
				add(davEntry(s.ID+"/", s.Created, 0, ""))
			}
			for _, s := range e.mounting {
				add(davEntry(s.ID+"/", s.Created, 0, ""))
			}
			e.mu.Unlock()
		}
	case ".conveyarr":
		if !find {
			http.ServeContent(w, r, name, epoch, strings.NewReader(marker))
			return
		}
		add(davEntry(name, epoch, int64(len(marker)), ""))
	default:
		id, file, _ := strings.Cut(name, "/")
		e.mu.Lock()
		s := e.streams[id]
		if s == nil && find {
			s = e.mounting[id]
		}
		e.mu.Unlock()
		if s == nil {
			http.NotFound(w, r)
			return
		}
		if file == "" && find {
			add(davEntry(id+"/", s.Created, 0, ""))
			if children {
				for i := range s.Files {
					add(davEntry(id+"/"+s.davName(i), s.Created, s.Files[i].Size, s.etag(i)))
				}
			}
			break
		}
		index, _, _ := strings.Cut(file, "-")
		i, err := strconv.Atoi(index)
		if err != nil || i < 0 || i >= len(s.Files) || file != s.davName(i) {
			http.NotFound(w, r)
			return
		}
		if !find {
			w.Header().Set("Last-Modified", s.Created.UTC().Format(http.TimeFormat))
			e.relay(w, r, s, i)
			return
		}
		add(davEntry(name, s.Created, s.Files[i].Size, s.etag(i)))
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(http.StatusMultiStatus)
	xml.NewEncoder(w).Encode(result)
}
