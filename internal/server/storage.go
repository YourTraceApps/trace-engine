package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"aigate/internal/files"
	"aigate/internal/models"
	"aigate/internal/pool"
	"aigate/internal/store"
)

// Storage: one folder on this computer the person's others can use, and the
// folders on theirs, opened here as drives. A drive is a WebDAV address on
// this gateway, /files/<computer>/<its name>/, with a password of its own.

const (
	storageOnKey       = "storage_on"
	storageFolderKey   = "storage_folder"
	storagePasswordKey = "storage_password"
	drivePath          = "/files/"
	driveUser          = "trace"

	// How long a computer has for what takes no time, to take in a part of
	// a file, and to say anything at all.
	driveQuick = 5 * time.Second
	driveWrite = 15 * time.Second
	driveRead  = 75 * time.Second
	// A Mac asks several times before it gives up, so one that has just
	// said nothing isn't waited for again at once.
	driveQuiet = 10 * time.Second
)

type storage struct {
	cfg   Config
	mu    sync.Mutex
	share *files.Share
	dir   string
	roads map[string]*http.Transport // to each computer, by ID
	quiet map[string]time.Time       // until when one that said nothing is taken to be gone
}

func newStorage(cfg Config) *storage {
	s := &storage{cfg: cfg, roads: map[string]*http.Transport{}, quiet: map[string]time.Time{}}
	cfg.Pool.SetFiles(s.on, s.serve)
	return s
}

func (s *storage) setting(k string) string {
	v, _ := s.cfg.Store.Setting(k)
	return v
}

func (s *storage) on() bool { return s.setting(storageOnKey) == "true" }

// folder is where the files are kept.
func (s *storage) folder() string {
	if d := s.setting(storageFolderKey); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "Trace Storage")
}

func (s *storage) serve(_ store.Member, c net.Conn) {
	sh, err := s.open()
	if err != nil {
		return // an unplugged disk, for one: nothing is made in its place
	}
	sh.Serve(c)
}

func (s *storage) open() (*files.Share, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	dir := s.folder()
	if s.share != nil && s.dir == dir {
		return s.share, nil
	}
	sh, err := files.Open(dir)
	if err != nil {
		return nil, err
	}
	if s.share != nil {
		s.share.Close()
	}
	s.share, s.dir = sh, dir
	return sh, nil
}

func (s *storage) close() {
	s.cfg.Pool.CloseFiles()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.share != nil {
		s.share.Close()
		s.share = nil
	}
}

// allowed says whether dir may be shared: a folder made for it, not a whole
// disk or home folder, which hold keys and settings.
func allowed(dir string) bool {
	if !filepath.IsAbs(dir) || filepath.Dir(dir) == dir {
		return false
	}
	real := dir
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		real = r
	}
	home, _ := os.UserHomeDir()
	if r, err := filepath.EvalSymlinks(home); err == nil {
		home = r
	}
	rel, err := filepath.Rel(real, home)
	return err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (s *storage) password() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.setting(storagePasswordKey); p != "" {
		return p, nil
	}
	p := rand.Text()
	return p, s.cfg.Store.SetSetting(storagePasswordKey, p)
}

func (s *storage) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /admin/pool/storage", func(w http.ResponseWriter, r *http.Request) {
		dir := s.folder()
		writeJSON(w, http.StatusOK, map[string]any{"on": s.on(), "folder": dir, "free_gb": models.FreeDiskGB(dir)})
	})
	mux.HandleFunc("PUT /admin/pool/storage", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			On     *bool  `json:"on"`
			Folder string `json:"folder"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.On == nil {
			poolError(w, http.StatusBadRequest, "bad_request", "Say whether your other computers can keep files on this one.")
			return
		}
		if extension.RefuseRules != nil && extension.RefuseRules(s.cfg.Pool, w) {
			return
		}
		fail := func() {
			poolError(w, http.StatusInternalServerError, "server_error", "Trace Engine couldn't finish that. Try again.")
		}
		if *in.On {
			dir := s.folder()
			if in.Folder != "" {
				dir = filepath.Clean(in.Folder)
			}
			if !allowed(dir) {
				poolError(w, http.StatusBadRequest, "bad_folder", "Choose a folder just for this, not a whole disk or your home folder.")
				return
			}
			if os.MkdirAll(dir, 0o700) != nil {
				poolError(w, http.StatusBadRequest, "bad_folder", "That folder can't be used. Choose another.")
				return
			}
			if s.cfg.Store.SetSetting(storageFolderKey, dir) != nil {
				fail()
				return
			}
		}
		if s.cfg.Store.SetSetting(storageOnKey, strconv.FormatBool(*in.On)) != nil {
			fail()
			return
		}
		if !*in.On {
			s.close()
		} else if _, err := s.open(); err != nil {
			poolError(w, http.StatusBadRequest, "bad_folder", "That folder can't be used. Choose another.")
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	// Where another computer's folder is on this one, once it has said yes.
	mux.HandleFunc("GET /admin/pool/members/{id}/storage", func(w http.ResponseWriter, r *http.Request) {
		m, ok := s.member(r.PathValue("id"))
		if !ok {
			poolError(w, http.StatusNotFound, "not_a_member", "That computer isn't one of yours.")
			return
		}
		s.cfg.Pool.WakeWait(r.Context(), m, wakeWait)
		c, done, err := s.cfg.Pool.OpenFiles(r.Context(), m)
		if err != nil {
			status, code, words := why(err, m.Name)
			poolError(w, status, code, words)
			return
		}
		c.Close()
		done()
		pass, err := s.password()
		if err != nil {
			poolError(w, http.StatusInternalServerError, "server_error", "Trace Engine couldn't finish that. Try again.")
			return
		}
		at := url.URL{Scheme: "http", Host: "127.0.0.1:" + strconv.Itoa(s.cfg.Port), Path: prefix(m) + "/"}
		writeJSON(w, http.StatusOK, map[string]string{"url": at.String(), "user": driveUser, "password": pass})
	})
}

func why(err error, name string) (int, string, string) {
	var te *pool.TunnelError
	if errors.As(err, &te) && te.Code == "storage_off" {
		return http.StatusForbidden, "storage_off", "On " + name + ", allow your other computers to keep files there."
	}
	return http.StatusBadGateway, "away", name + " isn't answering, or needs a newer Trace Engine."
}

func (s *storage) member(id string) (store.Member, bool) {
	ms, _ := s.cfg.Store.Members()
	for _, m := range ms {
		if m.ID == id {
			return m, true
		}
	}
	return store.Member{}, false
}

// prefix is a computer's drive on this gateway. A Mac names the drive after
// the last part.
func prefix(m store.Member) string {
	return drivePath + m.ID + "/" + strings.NewReplacer("/", "-", "\\", "-").Replace(m.Name)
}

// drive passes what the person's Finder, or anything like it, asks of a
// drive to the computer that has the files.
func (s *storage) drive(w http.ResponseWriter, r *http.Request) {
	pass, err := s.password()
	user, given, _ := r.BasicAuth()
	if err != nil || user != driveUser || subtle.ConstantTimeCompare([]byte(given), []byte(pass)) != 1 {
		w.Header().Set("WWW-Authenticate", `Basic realm="Trace Engine"`)
		http.Error(w, "Open this from Trace Engine.", http.StatusUnauthorized)
		return
	}
	id, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, drivePath), "/")
	m, ok := s.member(id)
	if !ok {
		http.NotFound(w, r)
		return
	}
	// A computer that went to sleep or lost its power says nothing at all,
	// and whoever asked, often Finder, freezes until it gets an answer.
	switch r.Method {
	case http.MethodGet, http.MethodPut, "COPY", "MOVE", http.MethodDelete:
	default:
		ctx, cancel := context.WithTimeout(r.Context(), driveQuick)
		defer cancel()
		r = r.WithContext(ctx)
	}
	s.mu.Lock()
	gone := time.Now().Before(s.quiet[id])
	s.mu.Unlock()
	if gone {
		http.Error(w, m.Name+" isn't answering.", http.StatusBadGateway)
		return
	}
	at := prefix(m)
	if r.URL.Path != at && !strings.HasPrefix(r.URL.Path, at+"/") {
		http.NotFound(w, r)
		return
	}
	(&httputil.ReverseProxy{
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL.Scheme, p.Out.URL.Host = "http", m.ID
			p.Out.Host = p.In.Host // the address in a move has it too
			p.Out.Header.Del("Authorization")
			p.Out.Header.Set(files.PrefixHeader, url.PathEscape(at))
		},
		Transport: s.road(m.ID),
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				s.mu.Lock()
				s.quiet[id] = time.Now().Add(driveQuiet)
				s.mu.Unlock()
				s.road(id).CloseIdleConnections()
			}
			status, _, words := why(err, m.Name)
			http.Error(w, words, status)
		},
	}).ServeHTTP(w, r)
}

// road is the connections to one computer, kept between requests.
func (s *storage) road(id string) *http.Transport {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.roads[id]
	if t == nil {
		t = &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				m, ok := s.member(id) // its address may have changed
				if !ok {
					return nil, net.ErrClosed
				}
				c, done, err := s.cfg.Pool.OpenFiles(ctx, m)
				if err != nil {
					return nil, err
				}
				return &road{Conn: c, done: sync.OnceFunc(done)}, nil
			},
			MaxIdleConnsPerHost: 4, IdleConnTimeout: 90 * time.Second, DisableCompression: true,
		}
		s.roads[id] = t
	}
	return t
}

type road struct {
	net.Conn
	done func()
}

func (r *road) Close() error { r.done(); return nil }

func (r *road) Read(b []byte) (int, error) {
	_ = r.Conn.SetReadDeadline(time.Now().Add(driveRead))
	return r.Conn.Read(b)
}

func (r *road) Write(b []byte) (int, error) {
	// The answer comes after the last of what is sent, so a long save keeps
	// the wait for it from running out.
	_ = r.Conn.SetReadDeadline(time.Now().Add(driveRead))
	_ = r.Conn.SetWriteDeadline(time.Now().Add(driveWrite))
	return r.Conn.Write(b)
}
