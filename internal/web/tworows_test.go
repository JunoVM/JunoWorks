// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package web

import (
	"strings"
	"testing"
)

// Two tool calls in one batch (a two-file run) give two tool rows.
func TestTranscriptTwoToolRows(t *testing.T) {
	ev := `{"ts":1,"event":"user","data":{"text":"two files"}}
{"ts":2,"event":"tool_call","data":{"id":"c1","name":"write","args":{"filePath":"a.txt"}}}
{"ts":2,"event":"tool_call","data":{"id":"c2","name":"write","args":{"filePath":"b.txt"}}}
{"ts":3,"event":"tool_result","data":{"id":"c1","name":"write","ok":true,"summary":"wrote a"}}
{"ts":3,"event":"tool_result","data":{"id":"c2","name":"write","ok":true,"summary":"wrote b"}}
{"ts":4,"event":"turn_end","data":{"reason":"final"}}
`
	out := renderLines(t, transcriptLines([]byte(ev)))
	if n := strings.Count(out, "toolrow"); n != 2 || !strings.Contains(out, "a.txt") || !strings.Contains(out, "b.txt") {
		t.Fatalf("rows=%d: %s", n, out)
	}
}
