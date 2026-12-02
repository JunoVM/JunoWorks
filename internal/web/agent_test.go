// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package web

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"log"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/JunoVM/junoworks/internal/junocode"
	"github.com/JunoVM/junoworks/internal/model"
)

func (e *env) api(method, path, body string) (int, []byte) {
	h := map[string]string{"Authorization": "Bearer " + e.s.Auth.Token, "Content-Type": "application/json"}
	r, b := e.do(method, path, h, body)
	return r.StatusCode, []byte(b)
}

func (e *env) runState(id string) model.Run {
	e.t.Helper()
	_, b := e.api("GET", "/api/runs/"+id, "")
	var r model.Run
	if err := json.Unmarshal(b, &r); err != nil {
		e.t.Fatalf("%v: %s", err, b)
	}
	return r
}

func (e *env) waitRun(id string, f func(model.Run) bool) model.Run {
	e.t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if r := e.runState(id); f(r) {
			return r
		}
	}
	e.t.Fatal("timeout")
	return model.Run{}
}

func agentProject(t *testing.T, e *env, ws string) {
	body := `{"name":"p","workspace":"` + ws + `","agent":{"provider":"mock","tools":["write_file"],"approve":{"run":"allow"}}}`
	if c, b := e.api("POST", "/api/projects", body); c != 201 {
		t.Fatalf("project %d %s", c, b)
	}
}

// TestAgentWorkflowAPI drives agent -> approval -> agent through the HTTP API
// against the mock junocode socket. With JUNOWORKS_IT set a real cell step
// runs first.
func TestAgentWorkflowAPI(t *testing.T) {
	m, err := junocode.NewMock(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	e := newEnvSock(t, m.Path)
	ws := t.TempDir()
	agentProject(t, e, ws)

	text := "name = w\nproject = p\n"
	first := ""
	if os.Getenv("JUNOWORKS_IT") != "" {
		text += "[step build]\nrun = echo built\n"
		first = "build"
	}
	text += "[step plan]\nkind = agent\nprompt = write out.txt\n"
	if first != "" {
		text += "after = build\n"
	}
	text += "[step gate]\nkind = approval\nafter = plan\nmessage = ship it?\n"
	if c, b := e.api("POST", "/api/workflows", `{"text":`+jsonStr(text)+`}`); c != 201 {
		t.Fatalf("workflow %d %s", c, b)
	}
	c, b := e.api("POST", "/api/workflows/w/run", "")
	if c != 201 {
		t.Fatalf("run %d %s", c, b)
	}
	var run model.Run
	json.Unmarshal(b, &run)

	r := e.waitRun(run.ID, func(r model.Run) bool {
		s := r.Step("plan")
		return s.State == model.Waiting && len(s.Pending) == 1
	})
	if p := r.Step("plan").Pending[0]; p.ID != "ap1" || p.Class != "write" {
		t.Fatalf("pending %+v", p)
	}
	// a decision with the wrong approval id is refused
	if c, _ := e.api("POST", "/api/runs/"+run.ID+"/steps/plan/approve?approval=ap9", ""); c != 409 {
		t.Errorf("unknown approval: %d", c)
	}
	if c, b := e.api("POST", "/api/runs/"+run.ID+"/steps/plan/approve?approval=ap1", ""); c != 200 {
		t.Fatalf("approve %d %s", c, b)
	}
	r = e.waitRun(run.ID, func(r model.Run) bool { return r.Step("gate").State == model.Waiting })
	if r.Step("plan").State != model.Succeeded {
		t.Fatalf("plan: %+v", r.Step("plan"))
	}
	if c, b := e.api("POST", "/api/runs/"+run.ID+"/steps/gate/approve", ""); c != 200 {
		t.Fatalf("gate %d %s", c, b)
	}
	r = e.waitRun(run.ID, func(r model.Run) bool { return model.Terminal(r.State) })
	if r.State != model.Succeeded {
		t.Fatalf("run %s", r.State)
	}

	// the session was created from the project template
	if len(m.Created) != 1 || m.Created[0].Cwd != ws || m.Created[0].Approve["run"] != "allow" {
		t.Errorf("create request %+v", m.Created)
	}
	if len(m.Answers) != 1 || m.Answers[0].Decision != "approve" {
		t.Errorf("answers %+v", m.Answers)
	}

	// transcript
	_, b = e.api("GET", "/api/runs/"+run.ID+"/steps/plan/transcript", "")
	var tr []struct{ Event string }
	json.Unmarshal(b, &tr)
	var kinds []string
	for _, x := range tr {
		kinds = append(kinds, x.Event)
	}
	if got := strings.Join(kinds, ","); got != "user,tool_call,approval,decision,tool_result,assistant,turn_end" {
		t.Errorf("transcript %s", got)
	}

	// audit shows the request and the human decision
	_, b = e.api("GET", "/api/audit", "")
	var au []model.AuditEntry
	json.Unmarshal(b, &au)
	var req, dec bool
	for _, a := range au {
		if a.Kind == model.AuditAgentRequest && a.Step == "plan" && strings.Contains(a.Detail, "ap1 write write_file") {
			req = true
		}
		if a.Kind == model.AuditApproval && a.Step == "plan" && a.Actor != "" && strings.Contains(a.Detail, "ap1") {
			dec = true
		}
	}
	if !req || !dec {
		t.Errorf("audit req=%v dec=%v: %+v", req, dec, au)
	}

	// pages render the transcript
	h := map[string]string{"Authorization": "Bearer " + e.s.Auth.Token}
	if rr, page := e.do("GET", "/runs/"+run.ID, h, ""); rr.StatusCode != 200 || !strings.Contains(page, "toolrow") {
		t.Errorf("run page %d", rr.StatusCode)
	}
}

func jsonStr(s string) string { b, _ := json.Marshal(s); return string(b) }

func TestAgentReject(t *testing.T) {
	m, _ := junocode.NewMock(t.TempDir())
	defer m.Close()
	m.Fail = true
	e := newEnvSock(t, m.Path)
	agentProject(t, e, t.TempDir())
	e.api("POST", "/api/workflows", `{"text":`+jsonStr("name = w\nproject = p\n[step a]\nkind = agent\nprompt = go\n")+`}`)
	_, b := e.api("POST", "/api/workflows/w/run", "")
	var run model.Run
	json.Unmarshal(b, &run)
	e.waitRun(run.ID, func(r model.Run) bool { return r.Step("a").State == model.Waiting })
	e.api("POST", "/api/runs/"+run.ID+"/steps/a/reject", "")
	r := e.waitRun(run.ID, func(r model.Run) bool { return model.Terminal(r.State) })
	if r.State != model.Failed || !strings.Contains(r.Step("a").Error, "provider failed") {
		t.Fatalf("%s %+v", r.State, r.Step("a"))
	}
	if len(m.Answers) != 1 || m.Answers[0].Decision != "deny" {
		t.Errorf("answers %+v", m.Answers)
	}
	_, b = e.api("GET", "/api/audit?kind=rejection", "")
	if !bytes.Contains(b, []byte("ap1")) {
		t.Errorf("rejection not audited: %s", b)
	}
}

func TestAgentNeedsTemplate(t *testing.T) {
	e := newEnvSock(t, "/nonexistent")
	e.api("POST", "/api/projects", `{"name":"p","workspace":"`+t.TempDir()+`"}`)
	e.api("POST", "/api/workflows", `{"text":`+jsonStr("name = w\nproject = p\n[step a]\nkind = agent\nprompt = go\n")+`}`)
	if c, _ := e.api("POST", "/api/workflows/w/run", ""); c < 400 {
		t.Fatalf("run without template: %d", c)
	}
}

func TestAgentDaemonDown(t *testing.T) {
	e := newEnvSock(t, "/nonexistent/sock")
	agentProject(t, e, t.TempDir())
	e.api("POST", "/api/workflows", `{"text":`+jsonStr("name = w\nproject = p\n[step a]\nkind = agent\nprompt = go\n")+`}`)
	_, b := e.api("POST", "/api/workflows/w/run", "")
	var run model.Run
	json.Unmarshal(b, &run)
	r := e.waitRun(run.ID, func(r model.Run) bool { return model.Terminal(r.State) })
	if r.State != model.Failed || !strings.Contains(r.Step("a").Error, "junocode") {
		t.Fatalf("%s %+v", r.State, r.Step("a"))
	}
}

func TestListenLoopbackOnly(t *testing.T) {
	for _, a := range []string{"0.0.0.0:0", "[::1]:0", "[::]:0", "localhost:0", "192.0.2.1:0", ":0"} {
		if l, err := Listen(a, false); err == nil {
			l.Close()
			t.Errorf("%s accepted", a)
		}
	}
	l, err := Listen("127.0.0.1:0", false)
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	if h, _, _ := net.SplitHostPort(l.Addr().String()); h != "127.0.0.1" {
		t.Errorf("bound %s", h)
	}
}

// TestSecretsNotLeaked checks that neither a secret value in the process
// environment nor the login token shows up in pages, API output or logs.
func TestSecretsNotLeaked(t *testing.T) {
	const val = "S3CR3T-VALUE-0123456789"
	t.Setenv("JW_TEST_SECRET", val)
	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)

	m, _ := junocode.NewMock(t.TempDir())
	defer m.Close()
	e := newEnvSock(t, m.Path)
	h := e.login()
	ws := t.TempDir()
	if c, b := e.api("POST", "/api/projects", `{"name":"p","workspace":"`+ws+`","secrets":["JW_TEST_SECRET"],"agent":{"approve":{}}}`); c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	e.api("POST", "/api/workflows", `{"text":`+jsonStr("name = w\nproject = p\n[step a]\nkind = agent\nprompt = go\n")+`}`)
	_, b := e.api("POST", "/api/workflows/w/run", "")
	var run model.Run
	json.Unmarshal(b, &run)
	e.waitRun(run.ID, func(r model.Run) bool { return r.Step("a").State == model.Waiting })
	e.api("POST", "/api/runs/"+run.ID+"/steps/a/approve", "")
	e.waitRun(run.ID, func(r model.Run) bool { return model.Terminal(r.State) })

	tok := e.s.Auth.Token
	pages := []string{"/projects", "/projects/p", "/workflows", "/workflows/w", "/workflows/w/edit", "/runs", "/runs/" + run.ID,
		"/audit", "/runs/" + run.ID + "/steps/a/transcript",
		"/api/projects", "/api/projects/p", "/api/workflows", "/api/runs", "/api/runs/" + run.ID, "/api/audit", "/api/session"}
	for _, p := range pages {
		r, body := e.do("GET", p, h, "")
		if r.StatusCode != 200 {
			t.Errorf("%s: %d", p, r.StatusCode)
		}
		if strings.Contains(body, val) || strings.Contains(body, tok) {
			t.Errorf("%s leaks a secret or the token", p)
		}
	}
	// the login page itself never carries the token
	if _, body := e.do("GET", "/login", nil, ""); strings.Contains(body, tok) {
		t.Error("login page leaks the token")
	}
	if strings.Contains(logs.String(), val) || strings.Contains(logs.String(), tok) {
		t.Error("log output leaks a secret or the token")
	}
	// everything stored on disk
	filepath.WalkDir(e.st.Root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if b, _ := os.ReadFile(p); bytes.Contains(b, []byte(val)) || bytes.Contains(b, []byte(tok)) {
				t.Errorf("%s holds a secret or the token", p)
			}
		}
		return nil
	})
}

// TestPromptRun starts a one-step agent run from a typed prompt, through the
// API and the project page form.
func TestPromptRun(t *testing.T) {
	m, err := junocode.NewMock(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	e := newEnvSock(t, m.Path)
	agentProject(t, e, t.TempDir())
	if c, _ := e.api("POST", "/api/projects/p/prompt", `{"prompt":"  "}`); c != 400 {
		t.Errorf("empty prompt: %d", c)
	}
	c, b := e.api("POST", "/api/projects/p/prompt", `{"prompt":"write out.txt"}`)
	if c != 201 {
		t.Fatalf("prompt %d %s", c, b)
	}
	var run model.Run
	json.Unmarshal(b, &run)
	r := e.waitRun(run.ID, func(r model.Run) bool {
		s := r.Step("agent")
		return s.State == model.Waiting && len(s.Pending) == 1
	})
	if r.Step("agent").Prompt != "write out.txt" {
		t.Errorf("step %+v", r.Step("agent"))
	}
	if c, b := e.api("POST", "/api/runs/"+run.ID+"/steps/agent/approve?approval=ap1", ""); c != 200 {
		t.Fatalf("approve %d %s", c, b)
	}
	e.waitRun(run.ID, func(r model.Run) bool { return r.State == model.Succeeded })

	h := e.login()
	h["Content-Type"] = "application/x-www-form-urlencoded"
	resp, _ := e.do("POST", "/projects/p/prompt", h, url.Values{"csrf": {e.csrf}, "prompt": {"again"}}.Encode())
	if resp.StatusCode != 303 || !strings.HasPrefix(resp.Header.Get("Location"), "/runs/") {
		t.Fatalf("form %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	id := strings.TrimPrefix(resp.Header.Get("Location"), "/runs/")
	e.api("POST", "/api/runs/"+id+"/cancel", "")
	e.waitRun(id, func(r model.Run) bool { return model.Terminal(r.State) })
}
