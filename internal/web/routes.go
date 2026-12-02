// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package web

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/JunoVM/junoworks/internal/engine"
	"github.com/JunoVM/junoworks/internal/model"
	"github.com/JunoVM/junoworks/internal/store"
	"github.com/JunoVM/junoworks/internal/users"
)

type projectForm struct {
	Action, CSRF string
	New          bool
	P            model.Project
}

func formProject(r *http.Request, name string) model.Project {
	if name == "" {
		name = strings.TrimSpace(r.PostFormValue("name"))
	}
	return model.Project{Name: name, Workspace: strings.TrimSpace(r.PostFormValue("workspace")),
		Policy: strings.TrimSpace(r.PostFormValue("policy")), Secrets: splitWords(r.PostFormValue("secrets")),
		Options: splitLines(r.PostFormValue("options")), Agent: formAgent(r)}
}

// formAgent reads the agent template section; all fields empty means none.
func formAgent(r *http.Request) *model.AgentTemplate {
	a := &model.AgentTemplate{Provider: strings.TrimSpace(r.PostFormValue("agent_provider")),
		Tools: splitWords(r.PostFormValue("agent_tools"))}
	for _, l := range splitLines(r.PostFormValue("agent_approve")) {
		k, v, _ := strings.Cut(l, "=")
		if a.Approve == nil {
			a.Approve = map[string]string{}
		}
		a.Approve[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	if a.Provider == "" && len(a.Tools) == 0 && a.Approve == nil {
		return nil
	}
	return a
}

type runView struct {
	model.Run
	Events []model.Event `json:"events"`
}

func (s *Server) runView(p *principal, id string) (runView, error) {
	r, err := p.St.Run(id)
	if err != nil {
		return runView{}, err
	}
	ev, err := p.St.Events(id)
	return runView{r, ev}, err
}

func (s *Server) routes() {
	m := http.NewServeMux()
	s.mux = m
	sub, _ := fs.Sub(staticFS, "static")
	m.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(sub)))
	m.HandleFunc("GET /{$}", s.guard(false, s.pHome))
	m.HandleFunc("GET /users", s.need(users.Admin, false, s.pUsers))
	m.HandleFunc("POST /users/{name}/{verb}", s.need(users.Admin, false, s.pUserEdit))
	m.HandleFunc("GET /api/dashboard", s.guard(true, s.aDashboard))
	m.HandleFunc("GET /login", func(w http.ResponseWriter, r *http.Request) {
		// A login link (/login?token=...) signs in and drops the token from
		// the address bar with a redirect.
		if tok := r.URL.Query().Get("token"); tok != "" {
			if id, _, ok := s.Auth.Login(tok); ok {
				http.SetCookie(w, &http.Cookie{Name: cookieName, Value: id, Path: "/", HttpOnly: true,
					SameSite: http.SameSiteLaxMode, MaxAge: int(sessionTTL.Seconds())})
				w.Header().Set("Referrer-Policy", "no-referrer")
				http.Redirect(w, r, "/", 303)
				return
			}
			time.Sleep(300 * time.Millisecond)
			s.page(w, nil, 401, "login", "Log in", nil, bad("bad token"))
			return
		}
		s.page(w, nil, 200, "login", "Log in", nil, nil)
	})
	m.HandleFunc("POST /login", s.login)
	m.HandleFunc("POST /logout", s.guard(false, func(w http.ResponseWriter, r *http.Request, p *principal) {
		if c, err := r.Cookie(cookieName); err == nil {
			s.Auth.Logout(c.Value)
		}
		http.SetCookie(w, &http.Cookie{Name: cookieName, Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
		http.Redirect(w, r, "/login", 303)
	}))

	// pages
	m.HandleFunc("GET /projects", s.guard(false, s.pProjects))
	m.HandleFunc("POST /projects", s.need(users.Admin, false, s.pProjectCreate))
	m.HandleFunc("GET /projects/{name}", s.guard(false, s.pProject))
	m.HandleFunc("POST /projects/{name}", s.need(users.Admin, false, s.pProjectSave))
	m.HandleFunc("POST /projects/{name}/delete", s.need(users.Admin, false, s.pProjectDelete))
	m.HandleFunc("POST /projects/{name}/prompt", s.need(users.Operator, false, s.pPrompt))
	m.HandleFunc("POST /prompt", s.need(users.Operator, false, s.pPrompt))
	m.HandleFunc("GET /workflows", s.guard(false, s.pWorkflows))
	m.HandleFunc("GET /workflows/new", s.need(users.Admin, false, s.pWorkflowNew))
	m.HandleFunc("POST /workflows", s.need(users.Admin, false, s.pWorkflowCreate))
	m.HandleFunc("GET /workflows/{name}", s.guard(false, s.pWorkflow))
	m.HandleFunc("GET /workflows/{name}/edit", s.need(users.Admin, false, s.pWorkflowEdit))
	m.HandleFunc("POST /workflows/{name}", s.need(users.Admin, false, s.pWorkflowSave))
	m.HandleFunc("POST /workflows/{name}/delete", s.need(users.Admin, false, s.pWorkflowDelete))
	m.HandleFunc("POST /workflows/{name}/run", s.need(users.Operator, false, s.pWorkflowRun))
	m.HandleFunc("GET /runs", s.guard(false, s.pRuns))
	m.HandleFunc("GET /runs/{id}", s.guard(false, s.pRun))
	m.HandleFunc("GET /runs/{id}/compare", s.guard(false, s.pCompare))
	m.HandleFunc("GET /api/runs/{id}/compare", s.guard(true, s.aCompare))
	m.HandleFunc("POST /runs/{id}/cancel", s.need(users.Operator, false, s.pCancel))
	m.HandleFunc("POST /runs/{id}/steps/{step}/{verb}", s.need(users.Operator, false, s.pDecide))
	m.HandleFunc("GET /runs/{id}/steps/{step}/log", s.guard(false, s.stepLogText))
	m.HandleFunc("GET /runs/{id}/steps/{step}/transcript", s.guard(false, s.stepTranscriptText))
	m.HandleFunc("GET /runs/{id}/events", s.guard(false, s.sse))
	m.HandleFunc("GET /runs/{id}/artifacts/{step}/{path...}", s.guard(false, s.artifact))
	m.HandleFunc("GET /audit", s.guard(false, s.pAudit))

	// JSON API
	m.HandleFunc("GET /api/session", s.guard(true, func(w http.ResponseWriter, r *http.Request, p *principal) {
		writeJSON(w, 200, map[string]string{"actor": p.Actor, "user": p.User, "role": p.Role, "kind": p.Kind, "csrf": p.CSRF})
	}))
	m.HandleFunc("GET /api/projects", s.guard(true, s.aProjects))
	m.HandleFunc("POST /api/projects", s.need(users.Admin, true, s.aProjectPut(true)))
	m.HandleFunc("GET /api/projects/{name}", s.guard(true, s.aProject))
	m.HandleFunc("PUT /api/projects/{name}", s.need(users.Admin, true, s.aProjectPut(false)))
	m.HandleFunc("DELETE /api/projects/{name}", s.need(users.Admin, true, s.aProjectDelete))
	m.HandleFunc("POST /api/projects/{name}/prompt", s.need(users.Operator, true, s.aPrompt))
	m.HandleFunc("GET /api/workflows", s.guard(true, s.aWorkflows))
	m.HandleFunc("POST /api/workflows", s.need(users.Admin, true, s.aWorkflowPut(true)))
	m.HandleFunc("GET /api/workflows/{name}", s.guard(true, s.aWorkflow))
	m.HandleFunc("PUT /api/workflows/{name}", s.need(users.Admin, true, s.aWorkflowPut(false)))
	m.HandleFunc("DELETE /api/workflows/{name}", s.need(users.Admin, true, s.aWorkflowDelete))
	m.HandleFunc("POST /api/workflows/{name}/run", s.need(users.Operator, true, s.aRun))
	m.HandleFunc("GET /api/runs", s.guard(true, s.aRuns))
	m.HandleFunc("GET /api/runs/{id}", s.guard(true, s.aRunGet))
	m.HandleFunc("POST /api/runs/{id}/cancel", s.need(users.Operator, true, s.aCancel))
	m.HandleFunc("POST /api/runs/{id}/steps/{step}/{verb}", s.need(users.Operator, true, s.aDecide))
	m.HandleFunc("GET /api/runs/{id}/steps/{step}/log", s.guard(true, s.aLog))
	m.HandleFunc("GET /api/runs/{id}/steps/{step}/transcript", s.guard(true, s.aTranscript))
	m.HandleFunc("GET /api/runs/{id}/events", s.guard(true, s.sse))
	m.HandleFunc("GET /api/runs/{id}/artifacts/{step}/{path...}", s.guard(true, s.artifact))
	m.HandleFunc("GET /api/users", s.need(users.Admin, true, func(w http.ResponseWriter, r *http.Request, p *principal) {
		type u struct{ Name, Role string }
		out := []u{}
		for n := range s.tenants {
			out = append(out, u{n, s.Auth.roleOf(n)})
		}
		slices.SortFunc(out, func(a, b u) int { return strings.Compare(a.Name, b.Name) })
		writeJSON(w, 200, out)
	}))
	m.HandleFunc("GET /api/audit", s.guard(true, s.aAudit))
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if err := CheckOrigin(r); err != nil && err != errNoOrigin {
		http.Error(w, err.Error(), 403)
		return
	}
	isJSON := strings.HasPrefix(r.Header.Get("Content-Type"), "application/json")
	tok := r.PostFormValue("token")
	if isJSON {
		var b struct{ Token string }
		json.NewDecoder(r.Body).Decode(&b)
		tok = b.Token
	}
	id, csrf, ok := s.Auth.Login(tok)
	if !ok {
		time.Sleep(300 * time.Millisecond)
		if isJSON {
			writeJSON(w, 401, map[string]string{"error": "bad token"})
		} else {
			s.page(w, nil, 401, "login", "Log in", nil, bad("bad token"))
		}
		return
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: id, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: int(sessionTTL.Seconds())})
	if isJSON {
		writeJSON(w, 200, map[string]string{"csrf": csrf})
		return
	}
	http.Redirect(w, r, "/", 303)
}

// ---- pages

func (s *Server) pProjects(w http.ResponseWriter, r *http.Request, p *principal) {
	ps, err := p.St.Projects()
	s.page(w, p, 200, "projects", "Projects", map[string]any{"Projects": ps,
		"Form": projectForm{Action: "/projects", CSRF: p.CSRF, New: true, P: newProjectDefaults()}}, err)
}

// newProjectDefaults prefills the create form: an agent template that asks
// before writes and network use, and an empty workspace (a folder is made).
func newProjectDefaults() model.Project {
	return model.Project{Agent: &model.AgentTemplate{Provider: "openai",
		Approve: map[string]string{"run": "allow", "write": "ask", "network": "ask", "spawn": "allow"}}}
}

// defaultWorkspace is used when the form leaves the workspace empty.
func defaultWorkspace(name string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, "junoworks", name)
	return dir, os.MkdirAll(dir, 0o700)
}

func (s *Server) pProjectCreate(w http.ResponseWriter, r *http.Request, p *principal) {
	pr := formProject(r, "")
	var err error
	if pr.Workspace == "" && model.ValidName(pr.Name) {
		pr.Workspace, err = defaultWorkspace(pr.Name)
	}
	if err == nil {
		err = s.saveProject(p, pr, true)
	}
	if err != nil {
		ps, _ := p.St.Projects()
		s.page(w, p, errCode(err), "projects", "Projects", map[string]any{"Projects": ps,
			"Form": projectForm{Action: "/projects", CSRF: p.CSRF, New: true, P: pr}}, err)
		return
	}
	http.Redirect(w, r, "/projects/"+pr.Name, 303)
}

func (s *Server) projectPage(w http.ResponseWriter, p *principal, code int, pr model.Project, err error) {
	ws, _ := p.St.Workflows()
	var mine []model.Workflow
	for _, x := range ws {
		if x.Project == pr.Name {
			mine = append(mine, x)
		}
	}
	runs, _ := p.St.Runs()
	var rr []model.Run
	for _, x := range runs {
		if x.Project == pr.Name && len(rr) < 10 {
			rr = append(rr, x)
		}
	}
	s.page(w, p, code, "project", "Project "+pr.Name, map[string]any{"P": pr, "Workflows": mine, "Runs": rr,
		"Form": projectForm{Action: "/projects/" + pr.Name, CSRF: p.CSRF, P: pr}}, err)
}

func (s *Server) pProject(w http.ResponseWriter, r *http.Request, p *principal) {
	pr, err := p.St.Project(r.PathValue("name"))
	if err != nil {
		s.fail(w, r, false, errCode(err), errText(err))
		return
	}
	s.projectPage(w, p, 200, pr, nil)
}

func (s *Server) pProjectSave(w http.ResponseWriter, r *http.Request, p *principal) {
	pr := formProject(r, r.PathValue("name"))
	if err := s.saveProject(p, pr, false); err != nil {
		s.projectPage(w, p, errCode(err), pr, err)
		return
	}
	http.Redirect(w, r, "/projects/"+pr.Name, 303)
}

func (s *Server) pProjectDelete(w http.ResponseWriter, r *http.Request, p *principal) {
	if err := s.deleteProject(p, r.PathValue("name")); err != nil {
		s.fail(w, r, false, errCode(err), errText(err))
		return
	}
	http.Redirect(w, r, "/projects", 303)
}

func (s *Server) pWorkflows(w http.ResponseWriter, r *http.Request, p *principal) {
	ws, err := p.St.Workflows()
	s.page(w, p, 200, "workflows", "Workflows", map[string]any{"Workflows": ws}, err)
}

const wfTemplate = `name = %s
project = %s

[step build]
run = echo hello
`

func (s *Server) editPage(w http.ResponseWriter, p *principal, code int, isNew bool, name, text string, err error) {
	action := "/workflows"
	if !isNew {
		action = "/workflows/" + name
	}
	s.page(w, p, code, "workflow_edit", "Edit workflow", map[string]any{"New": isNew, "Name": name,
		"Text": text, "Action": action}, err)
}

func (s *Server) pWorkflowNew(w http.ResponseWriter, r *http.Request, p *principal) {
	proj := r.URL.Query().Get("project")
	if proj == "" {
		proj = "PROJECT"
	}
	s.editPage(w, p, 200, true, "", fmt.Sprintf(wfTemplate, "NAME", proj), nil)
}

func (s *Server) pWorkflowCreate(w http.ResponseWriter, r *http.Request, p *principal) {
	text := r.PostFormValue("text")
	wf, err := s.saveWorkflow(p, text, "", true)
	if err != nil {
		s.editPage(w, p, errCode(err), true, "", text, err)
		return
	}
	http.Redirect(w, r, "/workflows/"+wf.Name, 303)
}

func (s *Server) pWorkflow(w http.ResponseWriter, r *http.Request, p *principal) {
	wf, err := p.St.Workflow(r.PathValue("name"))
	if err != nil {
		s.fail(w, r, false, errCode(err), errText(err))
		return
	}
	runs, _ := p.St.Runs()
	var rr []model.Run
	for _, x := range runs {
		if x.Workflow == wf.Name && len(rr) < 10 {
			rr = append(rr, x)
		}
	}
	s.page(w, p, 200, "workflow", "Workflow "+wf.Name, map[string]any{"W": wf, "Runs": rr}, nil)
}

func (s *Server) pWorkflowEdit(w http.ResponseWriter, r *http.Request, p *principal) {
	wf, err := p.St.Workflow(r.PathValue("name"))
	if err != nil {
		s.fail(w, r, false, errCode(err), errText(err))
		return
	}
	s.editPage(w, p, 200, false, wf.Name, wf.Text, nil)
}

func (s *Server) pWorkflowSave(w http.ResponseWriter, r *http.Request, p *principal) {
	text := r.PostFormValue("text")
	wf, err := s.saveWorkflow(p, text, r.PathValue("name"), false)
	if err != nil {
		s.editPage(w, p, errCode(err), false, r.PathValue("name"), text, err)
		return
	}
	http.Redirect(w, r, "/workflows/"+wf.Name, 303)
}

func (s *Server) pWorkflowDelete(w http.ResponseWriter, r *http.Request, p *principal) {
	if err := p.St.DeleteWorkflow(r.PathValue("name")); err != nil {
		s.fail(w, r, false, errCode(err), errText(err))
		return
	}
	http.Redirect(w, r, "/workflows", 303)
}

func (s *Server) pWorkflowRun(w http.ResponseWriter, r *http.Request, p *principal) {
	run, err := p.Eng.Start(r.PathValue("name"), p.Actor)
	if err != nil {
		s.fail(w, r, false, startCode(err), errText(err))
		return
	}
	http.Redirect(w, r, "/runs/"+run.ID, 303)
}

func (s *Server) pPrompt(w http.ResponseWriter, r *http.Request, p *principal) {
	name := r.PathValue("name")
	if name == "" {
		name = r.PostFormValue("project")
	}
	run, err := p.Eng.StartPrompt(name, r.PostFormValue("prompt"), p.Actor)
	if err != nil {
		s.fail(w, r, false, startCode(err), errText(err))
		return
	}
	http.Redirect(w, r, "/runs/"+run.ID, 303)
}

func (s *Server) aPrompt(w http.ResponseWriter, r *http.Request, p *principal) {
	var b struct {
		Prompt string `json:"prompt"`
	}
	if err := readBody(r, &b); err != nil {
		s.apiErr(w, r, err)
		return
	}
	run, err := p.Eng.StartPrompt(r.PathValue("name"), b.Prompt, p.Actor)
	if err != nil {
		s.fail(w, r, true, startCode(err), errText(err))
		return
	}
	writeJSON(w, 201, run)
}

func startCode(err error) int {
	if c := errCode(err); c != 500 {
		return c
	}
	return 400
}

func (s *Server) pRuns(w http.ResponseWriter, r *http.Request, p *principal) {
	rs, err := p.St.Runs()
	s.page(w, p, 200, "runs", "Runs", map[string]any{"Runs": rs}, err)
}

func (s *Server) pRun(w http.ResponseWriter, r *http.Request, p *principal) {
	v, err := s.runView(p, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, false, errCode(err), errText(err))
		return
	}
	logs := map[string]string{}
	tr := map[string][]TranscriptLine{}
	pools := map[string][]PoolSlot{}
	for _, st := range v.Steps {
		if st.Kind == model.KindAgent {
			b, _ := p.St.Transcript(v.ID, st.Name)
			tr[st.Name] = transcriptLines(b)
			pools[st.Name] = poolSlots(tr[st.Name])
		}
		if st.Kind == model.KindCell {
			b, _ := p.St.Log(v.ID, st.Name)
			logs[st.Name] = tailLog(b, 64<<10)
		}
	}
	pg := Page{Title: "Run " + v.ID, Actor: p.Actor, Role: p.Role, CSRF: p.CSRF, RunID: v.ID,
		Data: map[string]any{"Run": v.Run, "Logs": logs, "Transcripts": tr, "Pools": pools, "Events": v.Events}}
	s.render(w, "run", pg, 200)
}

// CompareCol is one variant of the comparison view.
type CompareCol struct {
	Variant, Step, Kind, State, Error string
	Exit                              int
	Duration                          string
	Log                               string
	Transcript                        []TranscriptLine
	Artifacts                         []string
}

// compareCols collects the steps that carry a variant label, in workflow order.
func (s *Server) compareCols(p *principal, run model.Run) []CompareCol {
	var cols []CompareCol
	for _, st := range run.Steps {
		if st.Variant == "" {
			continue
		}
		c := CompareCol{Variant: st.Variant, Step: st.Name, Kind: st.Kind, State: st.State, Error: st.Error,
			Exit: st.Exit, Artifacts: st.Artifacts}
		if !st.Started.IsZero() && !st.Ended.IsZero() {
			c.Duration = st.Ended.Sub(st.Started).Round(time.Millisecond).String()
		}
		if st.Kind == model.KindAgent {
			b, _ := p.St.Transcript(run.ID, st.Name)
			c.Transcript = transcriptLines(b)
		} else {
			b, _ := p.St.Log(run.ID, st.Name)
			c.Log = tailLog(b, 16<<10)
		}
		cols = append(cols, c)
	}
	return cols
}

func (s *Server) pCompare(w http.ResponseWriter, r *http.Request, p *principal) {
	run, err := p.St.Run(r.PathValue("id"))
	if err != nil {
		s.fail(w, r, false, errCode(err), errText(err))
		return
	}
	pg := Page{Title: "Compare " + run.ID, Actor: p.Actor, CSRF: p.CSRF, RunID: run.ID,
		Data: map[string]any{"Run": run, "Cols": s.compareCols(p, run)}}
	s.render(w, "compare", pg, 200)
}

func (s *Server) aCompare(w http.ResponseWriter, r *http.Request, p *principal) {
	run, err := p.St.Run(r.PathValue("id"))
	if err != nil {
		s.fail(w, r, true, errCode(err), errText(err))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"run": run.ID, "variants": s.compareCols(p, run)})
}

func (s *Server) pCancel(w http.ResponseWriter, r *http.Request, p *principal) {
	id := r.PathValue("id")
	if err := p.Eng.Cancel(id, p.Actor); err != nil {
		s.fail(w, r, false, 409, err.Error())
		return
	}
	http.Redirect(w, r, "/runs/"+id, 303)
}

func (s *Server) decide(r *http.Request, id, step, verb string, p *principal) error {
	if verb != "approve" && verb != "reject" && verb != "always" {
		return &httpErr{404, "unknown action"}
	}
	if run, err := p.St.Run(id); err == nil {
		if sr := run.Step(step); sr != nil && sr.Kind == model.KindAgent {
			ap := r.URL.Query().Get("approval")
			if ap == "" {
				ap = r.PostFormValue("approval")
			}
			if err := p.Eng.DecideAgent(id, step, ap, p.Actor, verb); err != nil {
				return &httpErr{409, err.Error()}
			}
			return nil
		}
	}
	if verb == "always" {
		return &httpErr{404, "unknown action"}
	}
	if err := p.Eng.Decide(id, step, p.Actor, verb == "approve"); err != nil {
		return &httpErr{409, err.Error()}
	}
	return nil
}

func (s *Server) pDecide(w http.ResponseWriter, r *http.Request, p *principal) {
	if err := s.decide(r, r.PathValue("id"), r.PathValue("step"), r.PathValue("verb"), p); err != nil {
		s.fail(w, r, false, errCode(err), errText(err))
		return
	}
	http.Redirect(w, r, "/runs/"+r.PathValue("id"), 303)
}

func (s *Server) stepLogText(w http.ResponseWriter, r *http.Request, p *principal) {
	b, err := p.St.Log(r.PathValue("id"), r.PathValue("step"))
	if err != nil {
		s.fail(w, r, false, errCode(err), errText(err))
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	io.WriteString(w, strings.ToValidUTF8(string(b), "?"))
}

func (s *Server) stepTranscriptText(w http.ResponseWriter, r *http.Request, p *principal) {
	b, err := p.St.Transcript(r.PathValue("id"), r.PathValue("step"))
	if err != nil {
		s.fail(w, r, false, errCode(err), errText(err))
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	io.WriteString(w, strings.ToValidUTF8(string(b), "?"))
}

func (s *Server) pAudit(w http.ResponseWriter, r *http.Request, p *principal) {
	es, err := s.audit(p, r.URL.Query().Get("kind"), r.URL.Query().Get("user"))
	s.page(w, p, 200, "audit", "Audit", map[string]any{"Entries": es, "Kind": r.URL.Query().Get("kind")}, err)
}

// audit lists the caller's own audit trail, newest first. An admin may name
// another user.
func (s *Server) audit(p *principal, kind, user string) ([]model.AuditEntry, error) {
	st := p.St
	if user != "" && user != p.User {
		t, ok := s.tenants[user]
		if users.RoleRank(p.Role) < users.RoleRank(users.Admin) {
			return nil, &httpErr{403, "requires role admin"}
		}
		if !ok {
			return nil, store.ErrNotFound
		}
		st = t.st
	}
	all, err := st.Audit()
	var out []model.AuditEntry
	for _, e := range slices.Backward(all) {
		if kind == "" || e.Kind == kind {
			out = append(out, e)
		}
	}
	return out, err
}

// ---- SSE and artifacts

func (s *Server) sse(w http.ResponseWriter, r *http.Request, p *principal) {
	id := r.PathValue("id")
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "no streaming", 500)
		return
	}
	ch, cancel := p.Eng.Subscribe(id)
	defer cancel()
	run, err := p.St.Run(id)
	if err != nil {
		s.fail(w, r, false, errCode(err), errText(err))
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("X-Accel-Buffering", "no")
	send := func(n engine.Notice) {
		b, _ := json.Marshal(n)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", n.Type, b)
		fl.Flush()
	}
	fmt.Fprint(w, ": ok\n\n")
	fl.Flush()
	if model.Terminal(run.State) {
		send(engine.Notice{Run: id, Type: "done", State: run.State})
		return
	}
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case n := <-ch:
			send(n)
			if n.Type == "done" {
				return
			}
		case <-tick.C:
			fmt.Fprint(w, ": keepalive\n\n")
			fl.Flush()
		case <-r.Context().Done():
			return
		}
	}
}

func (s *Server) artifact(w http.ResponseWriter, r *http.Request, p *principal) {
	api := strings.HasPrefix(r.URL.Path, "/api/")
	id, step, rel := r.PathValue("id"), r.PathValue("step"), r.PathValue("path")
	run, err := p.St.Run(id)
	if err != nil || !model.ValidStep(step) {
		s.fail(w, r, api, 404, "not found")
		return
	}
	sr := run.Step(step)
	rel = path.Clean(rel)
	if sr == nil || !fs.ValidPath(rel) || !slices.Contains(sr.Artifacts, rel) {
		s.fail(w, r, api, 404, "not found")
		return
	}
	dir, err := p.St.ArtifactDir(id, step)
	if err != nil {
		s.fail(w, r, api, 500, "internal error")
		return
	}
	f, err := os.OpenFile(dir+"/"+rel, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		s.fail(w, r, api, 404, "not found")
		return
	}
	defer f.Close()
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(rel)}))
	h.Set("Content-Security-Policy", "sandbox")
	io.Copy(w, f)
}

func reasoningDur(ms float64) string {
	if ms < 1000 {
		return fmt.Sprintf("%.0fms", ms)
	}
	return fmt.Sprintf("%.0fs", ms/1000)
}
