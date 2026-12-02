// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

// Package web is the HTTP front end: server-rendered pages, the JSON API and
// the SSE stream, behind token auth, CSRF and origin checks.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net"
	"net/http"
	"os/user"
	"slices"
	"strings"
	"time"

	"github.com/JunoVM/junoworks/internal/engine"
	"github.com/JunoVM/junoworks/internal/model"
	"github.com/JunoVM/junoworks/internal/store"
	"github.com/JunoVM/junoworks/internal/users"
)

//go:embed templates/*.html
var tmplFS embed.FS

//go:embed static
var staticFS embed.FS

type tenant struct {
	st  store.Store
	eng *engine.Engine
}

type ctxKey int

const socketKey ctxKey = 1

// Server wires the store, the engine and the auth state to HTTP.
type Server struct {
	St   store.Store
	Eng  *engine.Engine
	Auth *Auth
	User string
	// UsersPath is the users file edited from the Users page; empty keeps
	// edits in memory only.
	UsersPath string

	tenants map[string]tenant
	hosts   map[string]bool
	tmpl    map[string]*template.Template
	mux     *http.ServeMux
}

var funcs = template.FuncMap{
	"rich":  rich,
	"join":  func(s []string) string { return strings.Join(s, ", ") },
	"lines": func(s []string) string { return strings.Join(s, "\n") },
	"kv": func(m map[string]string) string {
		var l []string
		for k, v := range m {
			l = append(l, k+"="+v)
		}
		slices.Sort(l)
		return strings.Join(l, "\n")
	},
	"hasVariants": func(ss []model.StepRun) bool {
		for _, s := range ss {
			if s.Variant != "" {
				return true
			}
		}
		return false
	},
	// tone maps a run or step state to a Tabler colour name.
	"tone":      tone,
	"auditTone": auditTone,
	"dur": func(s model.StepRun) string {
		if s.Started.IsZero() {
			return ""
		}
		e := s.Ended
		if e.IsZero() {
			e = time.Now()
		}
		return e.Sub(s.Started).Round(time.Second).String()
	},
	"navItem": func(pg Page, key, href, icon, label string) navEntry {
		return navEntry{pg.Nav, key, href, icon, label}
	},
	"ts": func(t time.Time) string {
		if t.IsZero() {
			return "-"
		}
		return t.Local().Format("2006-01-02 15:04:05")
	},
}

var navOf = map[string]string{"dashboard": "home", "projects": "projects", "project": "projects",
	"workflows": "workflows", "workflow": "workflows", "workflow_edit": "workflows",
	"runs": "runs", "run": "runs", "compare": "runs", "audit": "audit", "users": "users"}

// New builds a Server. hosts are the Host header values accepted on TCP.
func New(st store.Store, eng *engine.Engine, auth *Auth) (*Server, error) {
	u := "user"
	if cu, err := user.Current(); err == nil {
		u = cu.Username
	}
	s := &Server{St: st, Eng: eng, Auth: auth, User: u, tenants: map[string]tenant{u: {st, eng}}, hosts: map[string]bool{}, tmpl: map[string]*template.Template{}}
	for _, p := range []string{"login", "error", "dashboard", "users", "projects", "project", "workflows", "workflow",
		"workflow_edit", "runs", "run", "compare", "audit"} {
		t, err := template.New(p).Funcs(funcs).ParseFS(tmplFS, "templates/layout.html", "templates/icons.html", "templates/forms.html", "templates/"+p+".html")
		if err != nil {
			return nil, err
		}
		s.tmpl[p] = t
	}
	auth.SetDefault(u)
	s.routes()
	return s, nil
}

// AddTenant gives user name a private store and engine. Call before serving.
func (s *Server) AddTenant(name string, st store.Store, eng *engine.Engine) {
	s.tenants[name] = tenant{st, eng}
}

// AllowHost registers a Host header value (host:port) accepted on TCP.
func (s *Server) AllowHost(h string) { s.hosts[strings.ToLower(h)] = true }

// AllowAddr registers a listen address and its localhost alias.
func (s *Server) AllowAddr(addr net.Addr) {
	_, port, err := net.SplitHostPort(addr.String())
	if err != nil {
		return
	}
	s.AllowHost(addr.String())
	if h, _, _ := net.SplitHostPort(addr.String()); h == "127.0.0.1" {
		s.AllowHost("localhost:" + port)
	}
}

// Handler is the full handler; viaSocket marks the unix-socket listener,
// whose peers were checked by SO_PEERCRED at accept.
func (s *Server) Handler(viaSocket bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; "+
			"connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		if !viaSocket && !s.hosts[strings.ToLower(r.Host)] {
			http.Error(w, "bad Host", http.StatusMisdirectedRequest)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		s.mux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), socketKey, viaSocket)))
	})
}

// httpErr carries a status code through the shared operations.
type httpErr struct {
	Code int
	Msg  string
}

func (e *httpErr) Error() string { return e.Msg }

func bad(f string, a ...any) error { return &httpErr{400, fmt.Sprintf(f, a...)} }

func errCode(err error) int {
	var he *httpErr
	switch {
	case errors.As(err, &he):
		return he.Code
	case errors.Is(err, store.ErrNotFound):
		return 404
	}
	return 500
}

func errText(err error) string {
	if errors.Is(err, store.ErrNotFound) {
		return "not found"
	}
	if errCode(err) == 500 {
		return "internal error: " + err.Error()
	}
	return err.Error()
}

type handler func(w http.ResponseWriter, r *http.Request, p *principal)

// guard authenticates, checks origin and CSRF on state-changing methods.
func (s *Server) guard(api bool, h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		viaSocket, _ := r.Context().Value(socketKey).(bool)
		p := s.Auth.Authenticate(r, s.User, viaSocket)
		if p == nil {
			if api || r.Method != http.MethodGet {
				s.fail(w, r, api, 401, "authentication required")
			} else {
				http.Redirect(w, r, "/login", http.StatusSeeOther)
			}
			return
		}
		t, ok := s.tenants[p.User]
		if !ok {
			s.fail(w, r, api, 401, "unknown user")
			return
		}
		p.St, p.Eng = t.st, t.eng
		if r.Method != http.MethodGet && r.Method != http.MethodHead && p.Kind != "socket" {
			if err := CheckOrigin(r); err != nil && (err != errNoOrigin || p.Kind == "session") {
				s.fail(w, r, api, 403, err.Error())
				return
			}
			if p.Kind == "session" && !CheckCSRF(r, p.CSRF) {
				s.fail(w, r, api, 403, "bad or missing CSRF token")
				return
			}
		}
		h(w, r, p)
	}
}

// need wraps a handler with a minimum role.
func (s *Server) need(role string, api bool, h handler) http.HandlerFunc {
	return s.guard(api, func(w http.ResponseWriter, r *http.Request, p *principal) {
		if users.RoleRank(p.Role) < users.RoleRank(role) {
			s.fail(w, r, api, 403, "requires role "+role)
			return
		}
		h(w, r, p)
	})
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, api bool, code int, msg string) {
	if api {
		writeJSON(w, code, map[string]string{"error": msg})
		return
	}
	s.render(w, "error", Page{Title: fmt.Sprintf("%d %s", code, msg), Err: msg}, code)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

// Page is the data every template gets.
type Page struct {
	Title string
	Actor string
	Role  string
	Nav   string
	CSRF  string
	Err   string
	RunID string
	Data  any
}

func (s *Server) render(w http.ResponseWriter, name string, pg Page, code int) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if code != 200 {
		w.WriteHeader(code)
	}
	pg.Nav = navOf[name]
	if err := s.tmpl[name].ExecuteTemplate(w, "layout", pg); err != nil {
		log.Printf("render %s: %v", name, err)
		fmt.Fprintf(w, "<!-- render error -->")
	}
}

func (s *Server) page(w http.ResponseWriter, p *principal, code int, name, title string, data any, err error) {
	pg := Page{Title: title, Data: data}
	if p != nil {
		pg.Actor, pg.Role, pg.CSRF = p.Actor, p.Role, p.CSRF
	}
	if err != nil {
		pg.Err = errText(err)
	}
	s.render(w, name, pg, code)
}

func auditTone(kind string) string {
	switch kind {
	case "policy_denied", "cancel":
		return "red"
	case "policy_allowed":
		return "green"
	case "approval":
		return "yellow"
	}
	return "blue"
}

type navEntry struct{ Cur, Key, Href, Icon, Label string }

func tone(state string) string {
	switch state {
	case model.Succeeded:
		return "green"
	case model.Failed, model.Interrupted:
		return "red"
	case model.Running:
		return "blue"
	case model.Waiting:
		return "yellow"
	}
	return "secondary"
}
