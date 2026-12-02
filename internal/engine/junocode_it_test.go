// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package engine

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/JunoVM/junoworks/internal/model"
	"github.com/JunoVM/junoworks/internal/store"
	"github.com/JunoVM/junoworks/internal/supervisor"
)

const itScript = `{"steps":[
{"tool_calls":[{"id":"1","name":"write","arguments":{"filePath":"out.txt","content":"hi\n"}}]},
{"text":"all done"}]}`

// TestAgentRealJunocode runs an agent step against a supervised junocode
// daemon with its mock provider: approval, then the answer.
func TestAgentRealJunocode(t *testing.T) {
	if os.Getenv("JUNOWORKS_IT") == "" {
		t.Skip("set JUNOWORKS_IT=1 (and JUNO_BIN, JUNOCODE_BIN) to run")
	}
	bin := os.Getenv("JUNOCODE_BIN")
	if bin == "" {
		t.Skip("JUNOCODE_BIN not set")
	}
	base, err := os.MkdirTemp("", "jw")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(base)
	cfgDir := filepath.Join(base, "juno", "config", "junocode")
	os.MkdirAll(cfgDir, 0o700)
	script := filepath.Join(base, "mock.json")
	os.WriteFile(script, []byte(itScript), 0o600)
	os.WriteFile(filepath.Join(cfgDir, "config"),
		[]byte("provider = mock:"+script+"\nmem-fallback = rlimit\n"), 0o600)

	sup := &supervisor.Supervisor{Bin: bin}
	sock, err := sup.Start("t", base, os.Environ())
	if err != nil {
		t.Fatal(err)
	}
	defer sup.Stop()

	st, err := store.Open(filepath.Join(base, "data"))
	if err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(base, "ws")
	os.MkdirAll(ws, 0o700)
	if err := st.PutProject(model.Project{Name: "p", Workspace: ws,
		Agent: &model.AgentTemplate{Provider: "mock", Approve: map[string]string{}}}); err != nil {
		t.Fatal(err)
	}
	w, err := model.ParseWorkflow("name = w\nproject = p\n[step a]\nkind = agent\nprompt = write out.txt\n")
	if err != nil {
		t.Fatal(err)
	}
	st.PutWorkflow(*w)
	e := New(Config{Store: st, JunocodeSock: sock})
	// the daemon needs a moment to bind its socket
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if _, err := os.Stat(sock); err == nil {
			break
		}
	}
	r, err := e.Start("w", "tester")
	if err != nil {
		t.Fatal(err)
	}
	cur := wait(t, st, r.ID, func(r model.Run) bool {
		s := stepOf(r, "a")
		return len(s.Pending) > 0 || r.State != model.Running
	})
	s := stepOf(cur, "a")
	if len(s.Pending) != 1 {
		t.Fatalf("no approval: %s %+v", cur.State, s)
	}
	if err := e.DecideAgent(r.ID, "a", "", "tester", "approve"); err != nil {
		t.Fatal(err)
	}
	done := wait(t, st, r.ID, func(r model.Run) bool { return r.State != model.Running })
	if done.State != model.Succeeded {
		t.Fatalf("state %s: %+v", done.State, done.Steps)
	}
	if b, _ := os.ReadFile(filepath.Join(ws, "out.txt")); string(b) != "hi\n" {
		t.Fatalf("out.txt = %q", b)
	}
	e.Shutdown(5 * time.Second)
}

func stepOf(r model.Run, name string) model.StepRun {
	for _, s := range r.Steps {
		if s.Name == name {
			return s
		}
	}
	return model.StepRun{}
}
