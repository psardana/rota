package server

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/psardana/rota/internal/model"
	"github.com/psardana/rota/internal/platform"
	"github.com/psardana/rota/internal/store"
)

// Handler serves the API under /api/ and the dashboard everywhere else.
// It only answers requests addressed to this machine (127.0.0.1 or
// localhost), and every change needs the X-Rota header, which a web page on
// another site cannot send without the browser asking first.
func Handler(s *Service, web fs.FS, port int) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		snap, err := s.Snapshot()
		reply(w, snap, err)
	})
	mux.HandleFunc("POST /api/jobs", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			model.Job
			Caller
			Ask bool `json:"ask"`
		}
		if !decode(w, r, &body) {
			return
		}
		a, err := s.AnnounceAs(body.Job, body.Ask, body.Caller)
		reply(w, a, err)
	})
	mux.HandleFunc("GET /api/jobs/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		a, err := s.Job(id)
		reply(w, a, err)
	})
	mux.HandleFunc("POST /api/jobs/{id}/ask", func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		var by Caller
		if r.ContentLength != 0 && !decode(w, r, &by) {
			return
		}
		a, err := s.AskAs(id, by)
		reply(w, a, err)
	})
	mux.HandleFunc("POST /api/jobs/{id}/checkin", func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		var by Caller
		if r.ContentLength != 0 && !decode(w, r, &by) {
			return
		}
		a, err := s.CheckinAs(id, by)
		reply(w, a, err)
	})
	mux.HandleFunc("POST /api/jobs/{id}/done", func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		var body struct{ Result, Note string }
		if r.ContentLength != 0 && !decode(w, r, &body) {
			return
		}
		a, err := s.Finish(id, strings.ToLower(body.Result), body.Note)
		reply(w, a, err)
	})
	mux.HandleFunc("POST /api/jobs/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		j, err := s.Cancel(id)
		reply(w, j, err)
	})
	mux.HandleFunc("PATCH /api/jobs/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		var body struct{ Priority string }
		if !decode(w, r, &body) {
			return
		}
		p, err := model.ParsePriority(body.Priority)
		if err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		j, err := s.SetPriority(id, p)
		reply(w, j, err)
	})
	mux.HandleFunc("POST /api/blocks", func(w http.ResponseWriter, r *http.Request) {
		var b model.Block
		if !decode(w, r, &b) {
			return
		}
		b, changes, err := s.AddBlock(b)
		reply(w, map[string]any{"block": b, "changes": changes}, err)
	})
	mux.HandleFunc("DELETE /api/blocks/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		reply(w, map[string]bool{"ok": true}, s.DeleteBlock(id))
	})
	mux.HandleFunc("POST /api/projects", func(w http.ResponseWriter, r *http.Request) {
		var p model.Project
		if !decode(w, r, &p) {
			return
		}
		p, err := s.AddProject(p)
		reply(w, p, err)
	})
	mux.HandleFunc("DELETE /api/projects/{name}", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]bool{"ok": true}, s.RemoveProject(r.PathValue("name")))
	})
	mux.HandleFunc("POST /api/usage", func(w http.ResponseWriter, r *http.Request) {
		var u model.UsageReading
		if !decode(w, r, &u) {
			return
		}
		reply(w, map[string]bool{"ok": true}, s.SetUsage(u))
	})
	mux.HandleFunc("GET /api/events", func(w http.ResponseWriter, r *http.Request) {
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		ev, err := s.Events(100, after)
		reply(w, ev, err)
	})
	mux.HandleFunc("POST /api/events/read", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ UpTo int64 }
		if !decode(w, r, &body) {
			return
		}
		reply(w, map[string]bool{"ok": true}, s.MarkRead(body.UpTo))
	})
	mux.HandleFunc("PUT /api/settings", func(w http.ResponseWriter, r *http.Request) {
		var set model.Settings
		if !decode(w, r, &set) {
			return
		}
		reply(w, set, s.SaveSettings(set))
	})
	enforceRoutes(mux, s)
	resourceRoutes(mux, s)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		fail(w, http.StatusNotFound, errors.New("no such endpoint"))
	})
	mux.Handle("/", http.FileServerFS(web))
	return guard(mux, port)
}

func guard(next http.Handler, port int) http.Handler {
	hosts := map[string]bool{}
	for _, h := range []string{"127.0.0.1", "localhost", "[::1]"} {
		hosts[h+":"+strconv.Itoa(port)] = true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hosts[r.Host] {
			http.Error(w, "Rota only answers on this "+platform.Noun(), http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if r.Header.Get("X-Rota") != "1" {
				fail(w, http.StatusForbidden, errors.New("missing X-Rota header"))
				return
			}
			if o := r.Header.Get("Origin"); o != "" && !hosts[strings.TrimPrefix(strings.TrimPrefix(o, "http://"), "https://")] {
				fail(w, http.StatusForbidden, errors.New("requests from other sites are refused"))
				return
			}
		}
		// Revalidate every time, so a new version of Rota never serves an old page.
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusBadRequest, errors.New("bad job id"))
		return 0, false
	}
	return id, true
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(v); err != nil {
		fail(w, http.StatusBadRequest, errors.New("bad JSON: "+err.Error()))
		return false
	}
	return true
}

func reply(w http.ResponseWriter, v any, err error) {
	if err != nil {
		code := http.StatusBadRequest
		switch {
		case errors.Is(err, store.ErrNotFound):
			code = http.StatusNotFound
		case errors.Is(err, errBadState):
			code = http.StatusConflict
		}
		fail(w, code, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

// Serve runs the daemon until ctx ends.
func Serve(ctx context.Context, s *Service, web fs.FS, port int) error {
	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: Handler(s, web, port), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		s.Tick()
		t := time.NewTicker(10 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.Tick()
			}
		}
	}()
	go func() {
		<-ctx.Done()
		sh, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sh)
	}()
	log.Printf("rota listening on http://127.0.0.1:%d", port)
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
