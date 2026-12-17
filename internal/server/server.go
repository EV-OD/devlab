package server

import (
	"encoding/json"
	"io/fs"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

type Server struct {
	cfg      Config
	tickets  []Ticket
	web      fs.FS
	limit    *limiter
	consoles *Registry
	access   *accessVerifier // set in access mode
}

// New wires the server. tasks is the directory tree holding <slug>/TASK.md
// (ignored when cfg.TasksDir is set); web is the built UI.
func New(cfg Config, tasks fs.FS, web fs.FS) (*Server, error) {
	if cfg.TasksDir != "" {
		tasks = os.DirFS(cfg.TasksDir)
	}
	tk, err := loadTickets(tasks)
	if err != nil {
		return nil, err
	}
	s := &Server{cfg: cfg, tickets: tk, web: web, limit: newLimiter(), consoles: newRegistry(cfg.MaxConsoles)}
	if cfg.AuthMode == "access" {
		s.access = newAccessVerifier(cfg.AccessTeam, cfg.AccessAUD)
	}
	return s, nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) })

	mux.HandleFunc("GET /api/session", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"authenticated": s.loggedIn(r), "mode": s.cfg.AuthMode})
	})
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.HandleFunc("POST /api/logout", s.handleLogout)

	mux.HandleFunc("GET /api/tickets", s.requireAuth(s.listTickets))
	mux.HandleFunc("GET /api/tickets/{slug}", s.requireAuth(s.getTicket))

	mux.HandleFunc("GET /api/targets", s.requireAuth(s.listTargets))
	mux.HandleFunc("GET /api/consoles", s.requireAuth(s.listConsoles))
	mux.HandleFunc("POST /api/consoles", s.requireAuth(s.createConsole))
	mux.HandleFunc("DELETE /api/consoles/{id}", s.requireAuth(s.deleteConsole))
	mux.HandleFunc("GET /api/consoles/{id}/ws", s.requireAuth(s.consoleWS))

	mux.Handle("/", s.static())
	return secure(mux)
}

// secure adds browser protections and refuses cross-site writes.
func secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self' ws: wss:; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
			if r.Method != http.MethodGet && r.Method != http.MethodHead && !sameOrigin(r) {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "cross-site request refused"})
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) static() http.Handler {
	dist, err := fs.Sub(s.web, "web/dist")
	if err != nil {
		log.Fatal(err)
	}
	files := http.FileServerFS(dist)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p != "" {
			if _, err := fs.Stat(dist, p); err != nil {
				r.URL.Path = "/" // single-page app: unknown paths load the app
			}
		}
		if strings.HasPrefix(r.URL.Path, "/assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) listTickets(w http.ResponseWriter, r *http.Request) {
	out := make([]Ticket, len(s.tickets))
	for i, t := range s.tickets {
		t.Markdown = ""
		out[i] = t
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getTicket(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	for _, t := range s.tickets {
		if t.Slug == slug {
			writeJSON(w, http.StatusOK, t)
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such ticket"})
}

func (s *Server) targetNames() []string {
	var names []string
	for _, t := range s.cfg.Targets {
		names = append(names, t.Name)
	}
	if s.cfg.AllowLocal {
		names = append(names, "local")
	}
	return names
}

func (s *Server) listTargets(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.targetNames())
}

type consoleInfo struct {
	ID      string    `json:"id"`
	Target  string    `json:"target"`
	Created time.Time `json:"created"`
	Alive   bool      `json:"alive"`
}

func info(c *Console) consoleInfo {
	return consoleInfo{c.ID, c.Target, c.Created, c.Alive()}
}

func (s *Server) listConsoles(w http.ResponseWriter, r *http.Request) {
	out := []consoleInfo{}
	for _, c := range s.consoles.All() {
		out = append(out, info(c))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createConsole(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Target string `json:"target"`
		Cols   int    `json:"cols"`
		Rows   int    `json:"rows"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad request"})
		return
	}
	if in.Cols < 20 || in.Cols > 500 {
		in.Cols = 100
	}
	if in.Rows < 5 || in.Rows > 200 {
		in.Rows = 30
	}
	if s.consoles.Count() >= s.cfg.MaxConsoles {
		writeJSON(w, http.StatusConflict, map[string]string{"error": errTooMany.Error()})
		return
	}
	var sh shell
	var err error
	switch {
	case in.Target == "local" && s.cfg.AllowLocal:
		sh, err = startLocal(in.Cols, in.Rows)
	default:
		var t *Target
		for i := range s.cfg.Targets {
			if s.cfg.Targets[i].Name == in.Target {
				t = &s.cfg.Targets[i]
			}
		}
		if t == nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown target"})
			return
		}
		sh, err = dialSSH(s.cfg, *t, in.Cols, in.Rows)
	}
	if err != nil {
		log.Printf("console %s: %v", in.Target, err)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "could not open a shell on " + in.Target + ": " + err.Error()})
		return
	}
	c := newConsole(in.Target, sh)
	if err := s.consoles.Add(c); err != nil {
		c.Close()
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusCreated, info(c))
}

func (s *Server) deleteConsole(w http.ResponseWriter, r *http.Request) {
	s.consoles.Remove(r.PathValue("id"))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

var upgrader = websocket.Upgrader{
	ReadBufferSize: 4096, WriteBufferSize: 16384,
	CheckOrigin: sameOrigin,
}

const (
	pingEvery = 25 * time.Second // keeps Cloudflare from closing an idle socket (100 s limit)
	pongWait  = 70 * time.Second
)

// consoleWS bridges one browser tab to a console. Binary frames carry terminal
// bytes in both directions; text frames carry JSON control messages.
func (s *Server) consoleWS(w http.ResponseWriter, r *http.Request) {
	c := s.consoles.Get(r.PathValue("id"))
	if c == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such console"})
		return
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.SetReadLimit(1 << 20)
	_ = conn.SetReadDeadline(time.Now().Add(pongWait))
	conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(pongWait)) })

	replay, out, unsub := c.Subscribe()
	defer unsub()
	if len(replay) > 0 {
		if conn.WriteMessage(websocket.BinaryMessage, replay) != nil {
			return
		}
	}

	stop := make(chan struct{})
	defer close(stop)
	go func() { // the only goroutine that writes to conn from here on
		tick := time.NewTicker(pingEvery)
		defer tick.Stop()
		for {
			select {
			case b, ok := <-out:
				if !ok {
					if !c.Alive() {
						_ = conn.WriteJSON(map[string]string{"type": "exit"})
					}
					conn.Close()
					return
				}
				if conn.WriteMessage(websocket.BinaryMessage, b) != nil {
					return
				}
			case <-tick.C:
				if conn.WriteMessage(websocket.PingMessage, nil) != nil {
					return
				}
			case <-stop:
				return
			}
		}
	}()

	for {
		typ, msg, err := conn.ReadMessage()
		if err != nil {
			return
		}
		switch typ {
		case websocket.BinaryMessage:
			_, _ = c.Write(msg)
		case websocket.TextMessage:
			var m struct {
				Type string `json:"type"`
				Cols int    `json:"cols"`
				Rows int    `json:"rows"`
			}
			if json.Unmarshal(msg, &m) == nil && m.Type == "resize" && m.Cols > 0 && m.Rows > 0 && m.Cols < 1000 && m.Rows < 500 {
				c.Resize(m.Cols, m.Rows)
			}
		}
	}
}
