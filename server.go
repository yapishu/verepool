package main

import (
	"embed"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
)

//go:embed web/*
var webFiles embed.FS

type Server struct {
	openEnrollment bool
	store          *Store
	dev            bool
}

func requestToken(r *http.Request) string {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if token == "" {
		if c, err := r.Cookie("vere_session"); err == nil {
			token = c.Value
		}
	}
	return token
}

func (s *Server) user(r *http.Request) (User, error) {
	token := requestToken(r)
	if token == "" {
		return User{}, &problem{401, "Sign in to continue"}
	}
	u, err := s.store.authenticate(token)
	if err != nil {
		return u, &problem{401, "Credential is invalid or revoked"}
	}
	return u, nil
}
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, err error) {
	var p *problem
	if errors.As(missing(err), &p) {
		writeJSON(w, p.Status, p)
		return
	}
	log.Printf("request error: %v", err)
	writeJSON(w, 500, &problem{500, "Unable to complete the request"})
}
func sameOrigin(r *http.Request) bool {
	if strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
		return true
	}
	origin, err := url.Parse(r.Header.Get("Origin"))
	return err == nil && origin.Host == r.Host && oneOf(origin.Scheme, "http", "https")
}
func localHost(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
	}
	return oneOf(host, "localhost", "127.0.0.1", "::1")
}
func (s *Server) handler() http.Handler {
	mux := http.NewServeMux()
	s.agentRoutes(mux)
	mux.HandleFunc("GET /api/v1/metrics", s.metricsHandler)
	mux.HandleFunc("GET /api/v1/metrics/series", s.metricsHandler)
	assets, _ := fs.Sub(webFiles, "web")
	tmpl := template.Must(template.ParseFS(webFiles, "web/index.html", "web/overview.html", "web/contributor.html", "web/public-task.html"))
	mux.HandleFunc("GET /about", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, assets, "about.html")
	})
	mux.HandleFunc("GET /contributors/{id}", s.contributorHandler(tmpl))
	mux.HandleFunc("GET /tasks/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var task publicTask
		now := s.store.now().Unix()
		err := s.store.db.QueryRowContext(r.Context(), `SELECT t.id,t.title,
		  CASE WHEN t.state='working' AND a.lease_until<=? THEN 'ready' ELSE coalesce(a.stage,t.state) END,
		  CASE WHEN t.state='working' AND a.lease_until<=? THEN '' ELSE coalesce(u.id,'') END,coalesce(u.name,'')
		  FROM tasks t LEFT JOIN attempts a ON a.task_id=t.id AND a.stage NOT IN ('done','interrupted')
		  LEFT JOIN users u ON u.id=a.owner WHERE t.id=?`, now, now, id).Scan(&task.ID, &task.Title, &task.Stage, &task.ContributorID, &task.Contributor)
		if err != nil {
			fail(w, err)
			return
		}
		if _, err = s.user(r); err == nil {
			http.Redirect(w, r, "/#task/"+task.ID, http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := tmpl.ExecuteTemplate(w, "public-task.html", task); err != nil {
			log.Print(err)
		}
	})
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServer(http.FS(assets))))
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		progress, err := s.store.overview(r.Context(), rankBy(r.URL.Query().Get("sort"), r.URL.Query().Get("dir")))
		if err != nil {
			fail(w, err)
			return
		}
		member, authErr := s.user(r)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := tmpl.Execute(w, map[string]any{"Dev": s.dev, "Member": authErr == nil, "User": member, "OpenEnrollment": s.openEnrollment, "Progress": progress, "ReportTemplate": reportTemplate, "VereGuide": vereGuide}); err != nil {
			log.Print(err)
		}
	})
	mux.HandleFunc("GET /overview", func(w http.ResponseWriter, r *http.Request) {
		progress, err := s.store.overview(r.Context(), rankBy(r.URL.Query().Get("sort"), r.URL.Query().Get("dir")))
		if err != nil {
			fail(w, err)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := tmpl.ExecuteTemplate(w, "progress", progress); err != nil {
			log.Print(err)
		}
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := s.store.db.PingContext(r.Context()); err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("POST /login", func(w http.ResponseWriter, r *http.Request) {
		var d struct {
			Token string `json:"token"`
			Role  string `json:"role"`
		}
		if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
			fail(w, invalid("invalid login"))
			return
		}
		if s.dev && d.Role != "" {
			if !oneOf(d.Role, "admin", "contributor", "reviewer", "verifier", "machine") {
				fail(w, forbidden())
				return
			}
			d.Token = id("dev_session_")
			_, err := s.store.db.Exec(`INSERT INTO credentials(hash,user_id) VALUES (?,?)`, digest([]byte(d.Token)), "dev_"+d.Role)
			if err != nil {
				fail(w, err)
				return
			}
		}
		u, err := s.store.authenticate(d.Token)
		if err != nil {
			fail(w, &problem{401, "Invalid credential"})
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "vere_session", Value: d.Token, Path: "/", HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode, MaxAge: 28800})
		writeJSON(w, 200, u)
	})
	mux.HandleFunc("POST /logout", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "vere_session", Value: "", Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
	mux.HandleFunc("GET /workspace", func(w http.ResponseWriter, r *http.Request) {
		state, err := s.store.snapshot(User{})
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, state)
	})
	mux.HandleFunc("GET /workspace/research", s.publicResearch)
	mux.HandleFunc("GET /workspace/research/{id}", s.publicResearch)
	mux.HandleFunc("GET /api/v1/research", s.researchHandler)
	mux.HandleFunc("GET /api/v1/research/{id}", s.researchHandler)
	mux.HandleFunc("GET /api/v1/state", func(w http.ResponseWriter, r *http.Request) {
		u, err := s.user(r)
		if err != nil {
			fail(w, err)
			return
		}
		state, err := s.store.snapshot(u)
		if err != nil {
			fail(w, err)
			return
		}
		state.Dev = s.dev
		writeJSON(w, 200, state)
	})
	mux.HandleFunc("POST /api/v1/commands", func(w http.ResponseWriter, r *http.Request) {
		u, err := s.user(r)
		if err != nil {
			fail(w, err)
			return
		}
		var c Command
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err = decoder.Decode(&c); err != nil {
			fail(w, invalid("invalid command: "+err.Error()))
			return
		}
		if decoder.Decode(new(any)) != io.EOF {
			fail(w, invalid("expected one command"))
			return
		}
		result, err := s.store.command(r.Context(), u, r.Header.Get("Idempotency-Key"), c)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, result)
	})
	mux.HandleFunc("POST /api/v1/artifacts", func(w http.ResponseWriter, r *http.Request) {
		u, err := s.user(r)
		if err != nil {
			fail(w, err)
			return
		}
		b, err := io.ReadAll(r.Body)
		if err != nil {
			fail(w, &problem{413, "artifact limit is 4 MiB"})
			return
		}
		h, err := s.store.upload(u, b, r.Header.Get("Content-Type"))
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 201, map[string]any{"hash": h, "size": len(b)})
	})
	mux.HandleFunc("GET /api/v1/artifacts/{hash}", func(w http.ResponseWriter, r *http.Request) {
		if _, err := s.user(r); err != nil {
			fail(w, err)
			return
		}
		h := r.PathValue("hash")
		if !hashPattern.MatchString(h) {
			fail(w, invalid("invalid artifact hash"))
			return
		}
		var b []byte
		if err := s.store.db.QueryRow(`SELECT body FROM artifacts WHERE hash=?`, h).Scan(&b); err != nil {
			fail(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename="`+h+`"`)
		w.Write(b)
	})
	mux.HandleFunc("GET /api/v1/attempts/{id}/packet", func(w http.ResponseWriter, r *http.Request) {
		u, err := s.user(r)
		if err != nil {
			fail(w, err)
			return
		}
		packet, err := s.store.packet(u, r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, packet)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		if s.dev && !localHost(r.Host) {
			fail(w, forbidden())
			return
		}
		if r.Method != "GET" && r.Method != "HEAD" && !sameOrigin(r) {
			fail(w, &problem{403, "same-origin request or Bearer credential required"})
			return
		}
		limit := int64(4 << 20)
		if r.URL.Path == "/mcp" {
			limit = 6 << 20
		} // Include the JSON envelope and base64 expansion.
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		mux.ServeHTTP(w, r)
	})
}
