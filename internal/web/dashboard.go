// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package web

import (
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/JunoVM/junoworks/internal/model"
	"github.com/JunoVM/junoworks/internal/users"
)

// PendingItem is one approval waiting for a human.
type PendingItem struct {
	Run      string `json:"run"`
	Step     string `json:"step"`
	Approval string `json:"approval,omitempty"`
	Text     string `json:"text"`
}

// Dashboard summarises the caller's runs for the home page.
type Dashboard struct {
	CellsRunning int                `json:"cells_running"`
	RunsActive   int                `json:"runs_active"`
	RunsToday    int                `json:"runs_today"`
	RunsFailed   int                `json:"runs_failed_today"`
	Pending      []PendingItem      `json:"pending"`
	Recent       []model.Run        `json:"recent"`
	Audit        []model.AuditEntry `json:"audit"`
	Projects     []string           `json:"projects"`
	Workflows    []model.Workflow   `json:"workflows"`
}

func (s *Server) dashboard(p *principal) (Dashboard, error) {
	d := Dashboard{Pending: []PendingItem{}, Recent: []model.Run{}, Audit: []model.AuditEntry{},
		Projects: []string{}, Workflows: []model.Workflow{}}
	if ps, err := p.St.Projects(); err == nil {
		for _, pr := range ps {
			d.Projects = append(d.Projects, pr.Name)
		}
	}
	if ws, err := p.St.Workflows(); err == nil {
		d.Workflows = ws
	}
	rs, err := p.St.Runs()
	if err != nil {
		return d, err
	}
	y, m, day := time.Now().Date()
	start := time.Date(y, m, day, 0, 0, 0, 0, time.Local)
	for _, r := range rs {
		if !model.Terminal(r.State) {
			d.RunsActive++
		}
		if !r.Created.Before(start) {
			d.RunsToday++
			if r.State == model.Failed {
				d.RunsFailed++
			}
		}
		if model.Terminal(r.State) {
			continue
		}
		for _, st := range r.Steps {
			if st.State == model.Running && (st.Kind == model.KindCell || st.Kind == model.KindFork) {
				d.CellsRunning++
			}
			if st.Kind == model.KindApproval && st.State == model.Waiting {
				d.Pending = append(d.Pending, PendingItem{Run: r.ID, Step: st.Name, Text: st.Message})
			}
			for _, a := range st.Pending {
				d.Pending = append(d.Pending, PendingItem{Run: r.ID, Step: st.Name, Approval: a.ID,
					Text: strings.TrimSpace(a.Class + " " + a.Tool + ": " + a.Summary)})
			}
		}
	}
	d.Recent = slices.Clone(rs[:min(len(rs), 8)])
	if as, err := s.audit(p, "", ""); err == nil {
		d.Audit = as[:min(len(as), 10)]
	}
	return d, nil
}

func (s *Server) pHome(w http.ResponseWriter, r *http.Request, p *principal) {
	d, err := s.dashboard(p)
	s.page(w, p, 200, "dashboard", "Dashboard", d, err)
}

func (s *Server) aDashboard(w http.ResponseWriter, r *http.Request, p *principal) {
	d, err := s.dashboard(p)
	if err != nil {
		s.apiErr(w, r, err)
		return
	}
	writeJSON(w, 200, d)
}

type userRow struct {
	Name, Role, Display string
	Disabled, Owner     bool
}

type usersPage struct {
	Rows      []userRow
	Token     string // a freshly reset token, shown once
	TokenUser string
}

func (s *Server) userRows() []userRow {
	var out []userRow
	for n := range s.tenants {
		d, off := s.Auth.accountOf(n)
		out = append(out, userRow{Name: n, Role: s.Auth.roleOf(n), Display: d, Disabled: off, Owner: n == s.User})
	}
	slices.SortFunc(out, func(a, b userRow) int { return strings.Compare(a.Name, b.Name) })
	return out
}

func (s *Server) pUsers(w http.ResponseWriter, r *http.Request, p *principal) {
	s.page(w, p, 200, "users", "Users", usersPage{Rows: s.userRows()}, nil)
}

// pUserEdit applies one admin action (rename, disable, enable, reset) to a
// user of the users file and audits it.
func (s *Server) pUserEdit(w http.ResponseWriter, r *http.Request, p *principal) {
	name, verb := r.PathValue("name"), r.PathValue("verb")
	if _, ok := s.tenants[name]; !ok || name == s.User {
		s.fail(w, r, false, 404, "no such editable user")
		return
	}
	display, off := s.Auth.accountOf(name)
	var hash, token, kind, detail string
	switch verb {
	case "rename":
		display = strings.TrimSpace(r.PostFormValue("display"))
		if len(display) > 64 || strings.ContainsAny(display, "\r\n\x00") {
			s.fail(w, r, false, 400, "bad display name")
			return
		}
		kind, detail = model.AuditUserRename, name+" display name: "+display
	case "disable", "enable":
		off = verb == "disable"
		kind, detail = model.AuditUserEnable, name
		if off {
			kind = model.AuditUserDisable
		}
	case "reset":
		var err error
		if token, err = users.NewToken(); err != nil {
			s.fail(w, r, false, 500, err.Error())
			return
		}
		hash = users.Hash(token)
		kind, detail = model.AuditUserReset, name
	default:
		s.fail(w, r, false, 404, "unknown action")
		return
	}
	if s.UsersPath != "" {
		err := users.File{Path: s.UsersPath}.Update(name, func(u *users.User) {
			u.Display, u.Disabled = display, off
			if hash != "" {
				u.Hash = hash
			}
		})
		if err != nil {
			s.fail(w, r, false, 500, err.Error())
			return
		}
	}
	s.Auth.SetAccount(name, display, off, hash)
	p.St.AppendAudit(model.AuditEntry{Time: time.Now(), Kind: kind, Actor: p.Actor, Detail: detail})
	if token != "" {
		s.page(w, p, 200, "users", "Users", usersPage{Rows: s.userRows(), Token: token, TokenUser: name}, nil)
		return
	}
	http.Redirect(w, r, "/users", 303)
}
