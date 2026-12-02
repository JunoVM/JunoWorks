// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package web

import (
	"bytes"
	"fmt"
	"html/template"
	"strings"
	"testing"
)

func renderLines(t *testing.T, ls []TranscriptLine) string {
	t.Helper()
	tm := mustTmpl(t)
	var b bytes.Buffer
	for _, l := range ls {
		if err := tm.ExecuteTemplate(&b, "tline", l); err != nil {
			t.Fatal(err)
		}
	}
	return b.String()
}

func TestTranscriptTimeline(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(`{"ts":1,"event":"user","data":{"text":"go <b>x</b>"}}` + "\n")
	for i := 0; i < 43; i++ {
		fmt.Fprintf(&sb, `{"ts":2,"event":"delta","data":{"text":"w%d "}}`+"\n", i)
	}
	sb.WriteString(`{"ts":3,"event":"usage","data":{"prompt":2300,"cached":1900,"completion":246,"total_prompt":5000,"total_completion":900}}` + "\n")
	sb.WriteString(`{"ts":4,"event":"assistant","data":{"text":"line1\nuse ` + "`x<y`" + ` <script>alert(1)</script>\n` + "```go\\nfmt.Println(1)\\n```" + `"}}` + "\n")
	sb.WriteString(`{"ts":5,"event":"approval","data":{"call":"c1","tool":"bash","summary":"s"}}` + "\n")
	sb.WriteString(`{"ts":6,"event":"tool_call","data":{"id":"c1","name":"bash","args":{"command":"python3 -m unittest"}}}` + "\n")
	sb.WriteString(`{"ts":7,"event":"decision","data":{"call":"c1","decision":"approve","by":"darius"}}` + "\n")
	sb.WriteString(`{"ts":8,"event":"tool_result","data":{"id":"c1","name":"bash","ok":false,"summary":"exit: 1 <script>bad()</script>"}}` + "\n")
	sb.WriteString(`{"ts":9,"event":"turn_end","data":{"reason":"final"}}` + "\n")
	ls := transcriptLines([]byte(sb.String()))
	out := renderLines(t, ls)
	if n := strings.Count(out, `msg assistant`); n != 1 {
		t.Errorf("assistant bubbles = %d", n)
	}
	if strings.Contains(out, "<b>delta</b>") || strings.Contains(out, "w42") || strings.Contains(out, "turn_end") || strings.Contains(out, "<b>usage</b>") {
		t.Errorf("raw event lines leaked: %s", out)
	}
	if strings.Count(out, "toolrow") != 1 || !strings.Contains(out, "<b>bash</b>: <span class=\"arg\">python3 -m unittest") {
		t.Errorf("tool row: %s", out)
	}
	for _, w := range []string{"approved by darius", `class="failed"`, "2.3k in (1.9k cached) · 246 out", "<code>x&lt;y</code>", "<pre><code>fmt.Println(1)</code></pre>"} {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q in %s", w, out)
		}
	}
	if strings.Contains(out, "<script>") || strings.Contains(out, "<b>x</b>") {
		t.Errorf("unescaped html: %s", out)
	}
}

func TestRichUnpaired(t *testing.T) {
	if got := string(rich("a ` b")); got != "a ` b" {
		t.Error(got)
	}
}

func mustTmpl(t *testing.T) *template.Template {
	t.Helper()
	tm, err := template.New("x").Funcs(funcs).ParseFS(tmplFS, "templates/forms.html")
	if err != nil {
		t.Fatal(err)
	}
	return tm
}
