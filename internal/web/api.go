// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package web

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/JunoVM/junoworks/internal/model"
)

func readBody(r *http.Request, v any) error {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return bad("bad JSON: %v", err)
	}
	return nil
}

var errNF = &httpErr{404, "not found"}

func (s *Server) apiErr(w http.ResponseWriter, r *http.Request, err error) {
	s.fail(w, r, true, errCode(err), errText(err))
}

func (s *Server) aProjects(w http.ResponseWriter, r *http.Request, p *principal) {
	ps, err := p.St.Projects()
	if err != nil {
		s.apiErr(w, r, err)
		return
	}
	if ps == nil {
		ps = []model.Project{}
	}
	writeJSON(w, 200, ps)
}

func (s *Server) aProject(w http.ResponseWriter, r *http.Request, p *principal) {
	pr, err := p.St.Project(r.PathValue("name"))
	if err != nil {
		s.apiErr(w, r, err)
		return
	}
	writeJSON(w, 200, pr)
}

func (s *Server) aProjectPut(create bool) handler {
	return func(w http.ResponseWriter, r *http.Request, p *principal) {
		var pr model.Project
		if err := readBody(r, &pr); err != nil {
			s.apiErr(w, r, err)
			return
		}
		if !create {
			if pr.Name != "" && pr.Name != r.PathValue("name") {
				s.apiErr(w, r, bad("name in body differs from the URL"))
				return
			}
			pr.Name = r.PathValue("name")
		}
		if err := s.saveProject(p, pr, create); err != nil {
			s.apiErr(w, r, err)
			return
		}
		code := 200
		if create {
			code = 201
		}
		writeJSON(w, code, pr)
	}
}

func (s *Server) aProjectDelete(w http.ResponseWriter, r *http.Request, p *principal) {
	if err := s.deleteProject(p, r.PathValue("name")); err != nil {
		s.apiErr(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) aWorkflows(w http.ResponseWriter, r *http.Request, p *principal) {
	ws, err := p.St.Workflows()
	if err != nil {
		s.apiErr(w, r, err)
		return
	}
	if ws == nil {
		ws = []model.Workflow{}
	}
	writeJSON(w, 200, ws)
}

func (s *Server) aWorkflow(w http.ResponseWriter, r *http.Request, p *principal) {
	wf, err := p.St.Workflow(r.PathValue("name"))
	if err != nil {
		s.apiErr(w, r, err)
		return
	}
	writeJSON(w, 200, wf)
}

func (s *Server) aWorkflowPut(create bool) handler {
	return func(w http.ResponseWriter, r *http.Request, p *principal) {
		var b struct {
			Text string `json:"text"`
		}
		if err := readBody(r, &b); err != nil {
			s.apiErr(w, r, err)
			return
		}
		expect := ""
		if !create {
			expect = r.PathValue("name")
		}
		wf, err := s.saveWorkflow(p, b.Text, expect, create)
		if err != nil {
			s.apiErr(w, r, err)
			return
		}
		code := 200
		if create {
			code = 201
		}
		writeJSON(w, code, wf)
	}
}

func (s *Server) aWorkflowDelete(w http.ResponseWriter, r *http.Request, p *principal) {
	if err := p.St.DeleteWorkflow(r.PathValue("name")); err != nil {
		s.apiErr(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) aRun(w http.ResponseWriter, r *http.Request, p *principal) {
	run, err := p.Eng.Start(r.PathValue("name"), p.Actor)
	if err != nil {
		s.fail(w, r, true, startCode(err), errText(err))
		return
	}
	writeJSON(w, 201, run)
}

func (s *Server) aRuns(w http.ResponseWriter, r *http.Request, p *principal) {
	rs, err := p.St.Runs()
	if err != nil {
		s.apiErr(w, r, err)
		return
	}
	if rs == nil {
		rs = []model.Run{}
	}
	writeJSON(w, 200, rs)
}

func (s *Server) aRunGet(w http.ResponseWriter, r *http.Request, p *principal) {
	v, err := s.runView(p, r.PathValue("id"))
	if err != nil {
		s.apiErr(w, r, err)
		return
	}
	if v.Events == nil {
		v.Events = []model.Event{}
	}
	writeJSON(w, 200, v)
}

func (s *Server) aCancel(w http.ResponseWriter, r *http.Request, p *principal) {
	if err := p.Eng.Cancel(r.PathValue("id"), p.Actor); err != nil {
		s.apiErr(w, r, &httpErr{409, err.Error()})
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) aDecide(w http.ResponseWriter, r *http.Request, p *principal) {
	if err := s.decide(r, r.PathValue("id"), r.PathValue("step"), r.PathValue("verb"), p); err != nil {
		s.apiErr(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) aLog(w http.ResponseWriter, r *http.Request, p *principal) {
	run, err := p.St.Run(r.PathValue("id"))
	if err != nil || run.Step(r.PathValue("step")) == nil {
		s.apiErr(w, r, errNF)
		return
	}
	b, err := p.St.Log(run.ID, r.PathValue("step"))
	if err != nil {
		s.apiErr(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]string{"log": tailLog(b, 4<<20)})
}

func (s *Server) aTranscript(w http.ResponseWriter, r *http.Request, p *principal) {
	run, err := p.St.Run(r.PathValue("id"))
	if err != nil || run.Step(r.PathValue("step")) == nil {
		s.apiErr(w, r, errNF)
		return
	}
	b, err := p.St.Transcript(run.ID, r.PathValue("step"))
	if err != nil {
		s.apiErr(w, r, err)
		return
	}
	out := []json.RawMessage{}
	for _, l := range strings.Split(string(b), "\n") {
		if l != "" && json.Valid([]byte(l)) {
			out = append(out, json.RawMessage(l))
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) aAudit(w http.ResponseWriter, r *http.Request, p *principal) {
	es, err := s.audit(p, r.URL.Query().Get("kind"), r.URL.Query().Get("user"))
	if err != nil {
		s.apiErr(w, r, err)
		return
	}
	if es == nil {
		es = []model.AuditEntry{}
	}
	writeJSON(w, 200, es)
}
