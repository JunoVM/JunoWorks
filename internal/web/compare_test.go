// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package web

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/JunoVM/junoworks/internal/model"
)

func TestCompareView(t *testing.T) {
	e := newEnv(t)
	now := time.Now()
	run := model.Run{ID: "abc123abc123", Workflow: "w", Project: "p", State: model.Succeeded, Created: now, Steps: []model.StepRun{
		{Name: "snap", Kind: "snapshot", State: model.Succeeded, Snapshot: "snap"},
		{Name: "v1", Kind: "fork", State: model.Succeeded, Variant: "fast", From: "snap", Started: now, Ended: now.Add(2 * time.Second),
			Artifacts: []string{"out/a.txt"}},
		{Name: "v2", Kind: "fork", State: model.Failed, Variant: "slow", From: "snap", Error: "exit status 3", Exit: 3},
		{Name: "ai", Kind: "agent", State: model.Succeeded, Variant: "agent"},
	}}
	if err := e.st.PutRun(run); err != nil {
		t.Fatal(err)
	}
	e.st.SetLog("abc123abc123", "v1", []byte("fast output\n"))
	e.st.SetLog("abc123abc123", "v2", []byte("slow <b>output</b>\n"))
	e.st.AppendTranscript("abc123abc123", "ai", []byte(`{"ts":1,"event":"assistant","data":{"text":"all done"}}`+"\n"))

	h := e.login()
	r, body := e.do("GET", "/runs/abc123abc123/compare", h, "")
	if r.StatusCode != 200 {
		t.Fatalf("%d %s", r.StatusCode, body)
	}
	for _, w := range []string{"fast output", "slow &lt;b&gt;output", "exit status 3", "all done", "/runs/abc123abc123/artifacts/v1/out/a.txt", `card-title">fast<`, `card-title">slow<`} {
		if !strings.Contains(body, w) {
			t.Errorf("missing %q", w)
		}
	}
	if strings.Contains(body, "<b>output") {
		t.Error("log not escaped")
	}
	if _, rb := e.do("GET", "/runs/abc123abc123", h, ""); !strings.Contains(rb, "/runs/abc123abc123/compare") {
		t.Error("run page has no compare link")
	}
	code, b := e.api("GET", "/api/runs/abc123abc123/compare", "")
	var out struct {
		Variants []CompareCol `json:"variants"`
	}
	if code != 200 || json.Unmarshal(b, &out) != nil || len(out.Variants) != 3 || out.Variants[1].Variant != "slow" ||
		!strings.Contains(out.Variants[0].Log, "fast output") {
		t.Fatalf("%d %s", code, b)
	}
	if r, _ := e.do("GET", "/runs/abc123abc123/compare", nil, ""); r.StatusCode != 303 {
		t.Errorf("unauthenticated: %d", r.StatusCode)
	}
}
