// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package web

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/JunoVM/junoworks/internal/engine"
	"github.com/JunoVM/junoworks/internal/model"
	"github.com/JunoVM/junoworks/internal/store"
	"github.com/JunoVM/junoworks/internal/users"
)

// addUser registers a user with a private store and engine; returns the token.
func (e *env) addUser(name, role string) string {
	e.t.Helper()
	st, err := store.Open(e.t.TempDir())
	if err != nil {
		e.t.Fatal(err)
	}
	eng := engine.New(engine.Config{Store: st})
	tok := name + "-token-" + strings.Repeat("x", 20)
	e.s.Auth.AddUser(name, role, users.Hash(tok))
	e.s.AddTenant(name, st, eng)
	return tok
}

func (e *env) as(tok, method, path, body string) (int, string) {
	h := map[string]string{"Authorization": "Bearer " + tok, "Content-Type": "application/json"}
	r, b := e.do(method, path, h, body)
	return r.StatusCode, b
}

const gateWF = "name = gate\nproject = p\n[step ok]\nkind = approval\nmessage = go?\n"

// seed stores the project and the gate workflow straight into a user's tree.
func (e *env) seed(name string) {
	e.t.Helper()
	st := e.s.tenants[name].st
	if err := st.PutProject(model.Project{Name: "p", Workspace: e.t.TempDir()}); err != nil {
		e.t.Fatal(err)
	}
	w, err := model.ParseWorkflow(gateWF)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := st.PutWorkflow(*w); err != nil {
		e.t.Fatal(err)
	}
}

func TestUserIsolation(t *testing.T) {
	e := newEnv(t)
	alice := e.addUser("alice", users.Operator)
	bob := e.addUser("bob", users.Operator)
	e.seed("alice")
	e.seed("bob") // same names in both trees do not collide

	c, b := e.as(alice, "POST", "/api/workflows/gate/run", "")
	if c != 201 {
		t.Fatalf("run %d %s", c, b)
	}
	var run model.Run
	json.Unmarshal([]byte(b), &run)
	if run.Actor != "api:alice" {
		t.Fatalf("actor %q", run.Actor)
	}
	id := run.ID

	for _, p := range []string{"/api/runs/" + id, "/api/runs/" + id + "/steps/ok/log",
		"/api/runs/" + id + "/steps/ok/transcript", "/api/runs/" + id + "/compare",
		"/api/runs/" + id + "/events", "/api/runs/" + id + "/artifacts/ok/x", "/runs/" + id} {
		if c, _ := e.as(bob, "GET", p, ""); c != 404 {
			t.Errorf("bob GET %s: %d", p, c)
		}
	}
	for _, p := range []string{"/api/runs/" + id + "/steps/ok/approve", "/api/runs/" + id + "/steps/ok/reject",
		"/api/runs/" + id + "/cancel"} {
		if c, _ := e.as(bob, "POST", p, ""); c != 404 && c != 409 {
			t.Errorf("bob POST %s: %d", p, c)
		}
	}
	_, rb := e.as(alice, "GET", "/api/runs/"+id, "")
	var got model.Run
	json.Unmarshal([]byte(rb), &got)
	if got.State != model.Running || got.Step("ok").State != model.Waiting {
		t.Fatalf("alice's run disturbed: %s", rb)
	}
	if _, l := e.as(bob, "GET", "/api/runs", ""); strings.Contains(l, id) {
		t.Fatalf("bob lists alice's run: %s", l)
	}
	if c, a := e.as(bob, "GET", "/api/audit", ""); c != 200 || strings.Contains(a, id) {
		t.Fatalf("audit %d %s", c, a)
	}
	if c, b := e.as(alice, "POST", "/api/runs/"+id+"/steps/ok/approve", ""); c != 200 {
		t.Fatalf("approve %d %s", c, b)
	}
	if _, a := e.as(alice, "GET", "/api/audit", ""); !strings.Contains(a, `"actor":"api:alice"`) {
		t.Fatalf("audit lacks alice: %s", a)
	}
	if _, l := e.api("GET", "/api/runs", ""); strings.Contains(string(l), id) {
		t.Fatalf("owner lists alice's run")
	}
	// bob cannot read alice's audit; the owner (admin) can
	if c, _ := e.as(bob, "GET", "/api/audit?user=alice", ""); c != 403 {
		t.Fatalf("cross audit: %d", c)
	}
	if c, a := e.api("GET", "/api/audit?user=alice", ""); c != 200 || !strings.Contains(string(a), "api:alice") {
		t.Fatalf("admin audit %d %s", c, a)
	}
}

func TestRoles(t *testing.T) {
	e := newEnv(t)
	op := e.addUser("olly", users.Operator)
	vw := e.addUser("vera", users.Viewer)
	e.seed("olly")
	e.seed("vera")
	ws := t.TempDir()
	wbody, _ := json.Marshal(map[string]string{"text": gateWF})

	// operator: runs and decides, cannot edit projects or workflows
	if c, _ := e.as(op, "POST", "/api/projects", `{"name":"q","workspace":"`+ws+`"}`); c != 403 {
		t.Errorf("operator creates project: %d", c)
	}
	if c, _ := e.as(op, "PUT", "/api/workflows/gate", string(wbody)); c != 403 {
		t.Errorf("operator edits workflow: %d", c)
	}
	if c, _ := e.as(op, "DELETE", "/api/projects/p", ""); c != 403 {
		t.Errorf("operator deletes project: %d", c)
	}
	if c, _ := e.as(op, "GET", "/api/users", ""); c != 403 {
		t.Errorf("operator lists users: %d", c)
	}
	c, b := e.as(op, "POST", "/api/workflows/gate/run", "")
	if c != 201 {
		t.Fatalf("operator run: %d %s", c, b)
	}
	var run model.Run
	json.Unmarshal([]byte(b), &run)
	if c, _ := e.as(op, "POST", "/api/runs/"+run.ID+"/steps/ok/approve", ""); c != 200 {
		t.Errorf("operator approve: %d", c)
	}

	// viewer: reads only
	if c, _ := e.as(vw, "GET", "/api/workflows", ""); c != 200 {
		t.Errorf("viewer read: %d", c)
	}
	if c, _ := e.as(vw, "POST", "/api/workflows/gate/run", ""); c != 403 {
		t.Errorf("viewer run: %d", c)
	}
	if c, _ := e.as(vw, "POST", "/api/runs/aaaaaaaaaaaa/cancel", ""); c != 403 {
		t.Errorf("viewer cancel: %d", c)
	}
	if c, _ := e.as(vw, "POST", "/api/runs/aaaaaaaaaaaa/steps/ok/approve", ""); c != 403 {
		t.Errorf("viewer approve: %d", c)
	}
	if c, _ := e.as(vw, "POST", "/api/projects", `{"name":"q","workspace":"`+ws+`"}`); c != 403 {
		t.Errorf("viewer creates project: %d", c)
	}

	// owner is admin: manages and lists users
	if c, l := e.api("GET", "/api/users", ""); c != 200 || !strings.Contains(string(l), "olly") {
		t.Errorf("admin users: %d %s", c, l)
	}
	if c, _ := e.as("bogus", "GET", "/api/projects", ""); c != 401 {
		t.Errorf("bad token: %d", c)
	}
}

func TestUserSessionLogin(t *testing.T) {
	e := newEnv(t)
	tok := e.addUser("sam", users.Viewer)
	r, b := e.do("POST", "/login", map[string]string{"Content-Type": "application/json", "Origin": e.ts.URL}, `{"token":"`+tok+`"}`)
	if r.StatusCode != 200 {
		t.Fatalf("login %d %s", r.StatusCode, b)
	}
	ck := r.Cookies()[0]
	h := map[string]string{"Cookie": ck.Name + "=" + ck.Value, "Origin": e.ts.URL}
	_, sb := e.do("GET", "/api/session", h, "")
	if !strings.Contains(sb, `"user":"sam"`) || !strings.Contains(sb, `"role":"viewer"`) {
		t.Fatalf("session %s", sb)
	}
}

func TestProjectFormAgentTemplate(t *testing.T) {
	e := newEnv(t)
	h := e.login()
	ws := t.TempDir()
	form := url.Values{"csrf": {e.csrf}, "name": {"fp"}, "workspace": {ws}, "agent_provider": {"mock"},
		"agent_tools": {"write_file, read_file"}, "agent_approve": {"run=allow\nwrite=ask"}}
	h["Content-Type"] = "application/x-www-form-urlencoded"
	if r, b := e.do("POST", "/projects", h, form.Encode()); r.StatusCode != 303 {
		t.Fatalf("create %d %s", r.StatusCode, b)
	}
	p, err := e.st.Project("fp")
	if err != nil || p.Agent == nil || p.Agent.Provider != "mock" || len(p.Agent.Tools) != 2 || p.Agent.Approve["write"] != "ask" {
		t.Fatalf("%+v %v", p, err)
	}
	delete(h, "Content-Type")
	if _, b := e.do("GET", "/projects/fp", h, ""); !strings.Contains(b, "write=ask") {
		t.Fatalf("form does not show the template: %.600s", b)
	}
}
