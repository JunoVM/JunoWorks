// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package web

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/JunoVM/junoworks/internal/junocode"
	"github.com/JunoVM/junoworks/internal/model"
)

func TestReasoningRendering(t *testing.T) {
	m, err := junocode.NewMock(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	m.Reasoning = "plan <script>alert(1)</script>"
	e := newEnvSock(t, m.Path)
	agentProject(t, e, t.TempDir())
	m.Approvals = -1 // no approval round: the turn ends at once
	e.api("POST", "/api/workflows", `{"text":`+jsonStr("name = w\nproject = p\n[step a]\nkind = agent\nprompt = go\n")+`}`)
	_, b := e.api("POST", "/api/workflows/w/run", "")
	var run model.Run
	json.Unmarshal(b, &run)
	e.waitRun(run.ID, func(r model.Run) bool { return model.Terminal(r.State) })

	h := e.login()
	_, page := e.do("GET", "/runs/"+run.ID, h, "")
	if !strings.Contains(page, "<details><summary>Reasoning (4s)</summary>") || strings.Contains(page, "<details open") {
		t.Errorf("not collapsed: %s", page)
	}
	if !strings.Contains(page, "&lt;script&gt;alert(1)") || strings.Contains(page, "<script>alert") {
		t.Error("reasoning not escaped")
	}
	if strings.Count(page, "Reasoning (") != 1 || strings.Contains(page, "<b>thinking</b>") {
		t.Error("expected exactly one reasoning line and no thinking line")
	}
	// the reasoning sits before the assistant output, never inside it
	ri, ai := strings.Index(page, "Reasoning ("), strings.Index(page, `msg assistant`)
	if ri < 0 || ai < ri {
		t.Errorf("order: reasoning %d assistant %d", ri, ai)
	}
	if i := strings.Index(page, `msg assistant`); strings.Contains(page[i:i+120], "alert") {
		t.Error("reasoning leaked into assistant text")
	}
}

func TestReasoningLines(t *testing.T) {
	tr := `{"ts":1,"event":"user","data":{"text":"hi"}}
{"ts":2,"event":"thinking","data":{}}
{"ts":3,"event":"reasoning","data":{"ms":1500,"bytes":10}}
{"ts":4,"event":"reasoning","data":{"ms":2500,"bytes":5}}
{"ts":5,"event":"assistant","data":{"text":"ok"}}
`
	ls := transcriptLines([]byte(tr))
	if len(ls) != 3 || !ls[1].Reasoning || ls[1].Dur != "4s" || ls[1].Detail != "" || ls[2].Event != "assistant" {
		t.Fatalf("%+v", ls)
	}
}
