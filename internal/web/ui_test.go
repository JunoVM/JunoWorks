// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package web

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/JunoVM/junoworks/internal/model"
	"github.com/JunoVM/junoworks/internal/users"
)

func rec(ts int, event string, data map[string]any) string {
	b, _ := json.Marshal(map[string]any{"ts": ts, "event": event, "data": data})
	return string(b) + "\n"
}

func toolRows(ls []TranscriptLine) (n int) {
	for _, l := range ls {
		if l.Kind == "tool" {
			n++
		}
	}
	return
}

// Two writes sharing one call id across turns, and parallel calls without
// ids, each keep their own row.
func TestToolPairing(t *testing.T) {
	var sb strings.Builder
	for turn := 0; turn < 2; turn++ {
		sb.WriteString(rec(1, "tool_call", map[string]any{"id": "call_0", "name": "write", "args": map[string]any{"filePath": fmt.Sprintf("f%d.py", turn), "content": "x"}}))
		sb.WriteString(rec(2, "approval", map[string]any{"call": "call_0", "tool": "write", "summary": "write"}))
		sb.WriteString(rec(3, "tool_result", map[string]any{"id": "call_0", "name": "write", "ok": true, "summary": fmt.Sprintf("wrote f%d.py", turn)}))
	}
	ls := transcriptLines([]byte(sb.String()))
	if toolRows(ls) != 2 || ls[0].Arg != "f0.py" || ls[1].Arg != "f1.py" || ls[0].First != "wrote f0.py" || ls[1].First != "wrote f1.py" {
		t.Fatalf("reused id: %+v", ls)
	}

	sb.Reset()
	sb.WriteString(rec(1, "tool_call", map[string]any{"name": "bash", "args": map[string]any{"command": "a"}}))
	sb.WriteString(rec(1, "tool_call", map[string]any{"name": "bash", "args": map[string]any{"command": "b"}}))
	sb.WriteString(rec(2, "tool_result", map[string]any{"name": "bash", "ok": true, "summary": "ra"}))
	sb.WriteString(rec(2, "tool_result", map[string]any{"name": "bash", "ok": true, "summary": "rb"}))
	ls = transcriptLines([]byte(sb.String()))
	if toolRows(ls) != 2 || ls[0].First != "ra" || ls[1].First != "rb" {
		t.Fatalf("no ids: %+v", ls)
	}
}

const subFixture = `{"ts":1,"event":"tool_call","data":{"id":"sp","name":"spawn_agent","args":{"prompt":"do it"}}}
{"ts":2,"event":"sub_start","data":{"sub":"s1"}}
{"ts":3,"event":"tool_call","data":{"sub":"s1","id":"c1","name":"bash","args":{"command":"make"}}}
{"ts":4,"event":"tool_result","data":{"sub":"s1","id":"c1","name":"bash","ok":true,"summary":"exit: 0"}}
{"ts":5,"event":"sub_end","data":{"sub":"s1","reason":"final","steps":2}}
{"ts":6,"event":"tool_result","data":{"id":"sp","name":"spawn_agent","ok":true,"summary":"subagent s1: stopped: final after 2 steps, 10 tokens\nslot: s1, files changed: 3 (cell_diff and cell_merge it)\nfinal answer:\nok"}}
{"ts":7,"event":"tool_call","data":{"id":"x","name":"cell_exec","args":{"slot":"s2","command":"true"}}}
{"ts":8,"event":"tool_result","data":{"id":"x","name":"cell_exec","ok":true,"summary":"exit: 0"}}
`

func TestSubTimeline(t *testing.T) {
	ls := transcriptLines([]byte(subFixture))
	if toolRows(ls) != 2 || len(ls[0].Children) != 1 || ls[0].SubSlot != "s1" || ls[0].SubNote != "final, 2 steps" {
		t.Fatalf("%+v", ls)
	}
	out := renderLines(t, ls)
	for _, w := range []string{`<details class="subtl" open><summary>subagent s1: final, 2 steps</summary>`, "<b>bash</b>: <span class=\"arg\">make"} {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q in %s", w, out)
		}
	}
	if strings.Index(out, "make") < strings.Index(out, "subagent s1") {
		t.Error("child before its parent")
	}
	pool := poolSlots(ls)
	if len(pool) != 2 || pool[0] != (PoolSlot{"s1", "subagent: final, 2 steps", "", "3"}) || pool[1].Slot != "s2" || pool[1].Last != "exit: 0" {
		t.Fatalf("pool %+v", pool)
	}
}

func TestPoolFromList(t *testing.T) {
	ls := transcriptLines([]byte(rec(1, "tool_call", map[string]any{"id": "l", "name": "cell_list"}) +
		rec(2, "tool_result", map[string]any{"id": "l", "name": "cell_list", "ok": true, "summary": "s1 running disk=1M last exit=0\ns2 free\n"})))
	p := poolSlots(ls)
	if len(p) != 2 || p[0].State != "running" || p[0].Last != "exit 0" || p[1].State != "free" {
		t.Fatalf("%+v", p)
	}
}

func TestPromptRunPages(t *testing.T) {
	e := newEnv(t)
	h := map[string]string{"Authorization": "Bearer " + e.s.Auth.Token}
	e.st.PutRun(model.Run{ID: "aaaaaaaaaaaa", Workflow: "prompt", Project: "p", State: "succeeded", Created: time.Now()})
	_, b := e.do("GET", "/runs/aaaaaaaaaaaa", h, "")
	if strings.Contains(b, `/workflows/prompt`) || !strings.Contains(b, "Prompt run") {
		t.Errorf("run page: %s", b)
	}
	_, b = e.do("GET", "/runs", h, "")
	if strings.Contains(b, `/workflows/prompt`) || !strings.Contains(b, "prompt run") || !strings.Contains(b, `href="/#new-run"`) {
		t.Errorf("runs page: %s", b)
	}
	_, b = e.do("GET", "/", h, "")
	if !strings.Contains(b, `id="new-run"`) {
		t.Error("dashboard lacks the new-run anchor")
	}
}

func TestStableToken(t *testing.T) {
	d := t.TempDir()
	a, err := StableToken(d)
	if err != nil || len(a) != 64 {
		t.Fatal(a, err)
	}
	if fi, _ := os.Stat(filepath.Join(d, "login-token")); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	if b, err := StableToken(d); err != nil || b != a {
		t.Errorf("second: %q %v", b, err)
	}
	os.Chmod(filepath.Join(d, "login-token"), 0o644)
	if _, err := StableToken(d); err == nil {
		t.Error("loose mode accepted")
	}
	if NewAuth().Token == NewAuth().Token {
		t.Error("default token must differ per start")
	}
}

func TestUserEdit(t *testing.T) {
	e := newEnv(t)
	e.s.UsersPath = filepath.Join(t.TempDir(), "users.json")
	uf := users.File{Path: e.s.UsersPath}
	tok := e.addUser("alice", users.Operator)
	if _, err := uf.Add("alice", users.Operator); err != nil {
		t.Fatal(err)
	}
	uf.Update("alice", func(u *users.User) { u.Hash = users.Hash(tok) })
	admin := map[string]string{"Authorization": "Bearer " + e.s.Auth.Token, "Content-Type": "application/x-www-form-urlencoded"}
	post := func(path, body string) int { r, _ := e.do("POST", path, admin, body); return r.StatusCode }

	if c := post("/users/alice/rename", url.Values{"display": {"Alice A."}}.Encode()); c != 303 {
		t.Fatalf("rename %d", c)
	}
	if c := post("/users/alice/disable", ""); c != 303 {
		t.Fatalf("disable %d", c)
	}
	if r, _ := e.do("GET", "/api/projects", map[string]string{"Authorization": "Bearer " + tok}, ""); r.StatusCode != 401 {
		t.Errorf("disabled user still in: %d", r.StatusCode)
	}
	post("/users/alice/enable", "")
	r, b := e.do("POST", "/users/alice/reset", admin, "")
	if r.StatusCode != 200 || !strings.Contains(b, "shown once") {
		t.Fatalf("reset %d %s", r.StatusCode, b)
	}
	if r, _ := e.do("GET", "/api/projects", map[string]string{"Authorization": "Bearer " + tok}, ""); r.StatusCode != 401 {
		t.Errorf("old token works: %d", r.StatusCode)
	}
	us, _ := uf.Load()
	if us[0].Display != "Alice A." || us[0].Disabled || us[0].Hash == users.Hash(tok) {
		t.Errorf("file %+v", us[0])
	}
	au, _ := e.st.Audit()
	kinds := ""
	for _, a := range au {
		kinds += a.Kind + " "
	}
	for _, k := range []string{model.AuditUserRename, model.AuditUserDisable, model.AuditUserEnable, model.AuditUserReset} {
		if !strings.Contains(kinds, k) {
			t.Errorf("no audit %s in %s", k, kinds)
		}
	}
	// operators cannot edit users; the owner cannot be edited
	op := map[string]string{"Authorization": "Bearer " + e.addUser("bob", users.Operator), "Content-Type": "application/x-www-form-urlencoded"}
	if c := post("/users/"+e.s.User+"/disable", ""); c != 404 {
		t.Errorf("owner edit %d", c)
	}
	if r, _ := e.do("POST", "/users/alice/disable", op, ""); r.StatusCode != 403 {
		t.Errorf("operator edit %d", r.StatusCode)
	}
}

// The live renderer runs on the fixtures under node when it is present.
func TestAppJS(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "fixture.jsonl"), []byte(subFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, "testdata/app_test.js", "static/app.js", filepath.Join(dir, "fixture.jsonl")).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
