// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package web

import (
	"encoding/json"
	"fmt"
	"html/template"
	"regexp"
	"sort"
	"strings"
	"time"
)

const maxResult = 20 << 10

// TranscriptLine is one rendered item of the agent timeline. Kind is one of
// user, assistant, tool, usage, reasoning or event.
type TranscriptLine struct {
	Time  string
	Event string
	Text  string
	Kind  string `json:",omitempty"`
	// Reasoning marks the one collapsed reasoning line of a turn: Dur is
	// its label ("4s"), Detail the text when the daemon sent it.
	Reasoning bool   `json:",omitempty"`
	Dur       string `json:",omitempty"`
	Detail    string `json:",omitempty"`
	// Tool rows: the call, its decision badge and its result.
	Tool      string `json:",omitempty"`
	Arg       string `json:",omitempty"`
	Badge     string `json:",omitempty"`
	HasResult bool   `json:",omitempty"`
	Failed    bool   `json:",omitempty"`
	First     string `json:",omitempty"`
	Full      string `json:",omitempty"`
	Note      string `json:",omitempty"`
	Slot      string `json:",omitempty"`
	// spawn_agent rows: the subagent slot, how it ended and its timeline.
	SubSlot  string            `json:",omitempty"`
	SubNote  string            `json:",omitempty"`
	Children []*TranscriptLine `json:",omitempty"`
}

func clean(s string) string { return strings.ToValidUTF8(s, "?") }

// argSummary picks a short one-line description of a tool call's arguments.
func argSummary(args map[string]any) string {
	for _, k := range []string{"command", "path", "file_path", "file", "pattern", "url", "query"} {
		if v, ok := args[k].(string); ok && v != "" {
			return shorten(v, 100)
		}
	}
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if v, ok := args[k].(string); ok && v != "" && k != "content" && k != "text" {
			return shorten(v, 100)
		}
	}
	return ""
}

func shorten(s string, n int) string {
	s = clean(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i] + " ..."
	}
	if r := []rune(s); len(r) > n {
		s = string(r[:n]) + "..."
	}
	return s
}

func badgeText(decision, by string) string {
	switch {
	case by == "policy:allow":
		return "auto-allowed"
	case strings.HasPrefix(by, "policy"):
		return "denied by policy"
	case decision == "deny":
		return "denied by " + by
	case decision == "always":
		return "always allowed by " + by
	case by == "":
		return "approved"
	}
	return "approved by " + by
}

func humanN(n float64) string {
	if n >= 1000 {
		return fmt.Sprintf("%.1fk", n/1000)
	}
	return fmt.Sprintf("%d", int(n))
}

func usageText(d map[string]any) string {
	f := func(k string) float64 { v, _ := d[k].(float64); return v }
	s := humanN(f("prompt")) + " in"
	if c := f("cached"); c > 0 {
		s += " (" + humanN(c) + " cached)"
	}
	s += " · " + humanN(f("completion")) + " out"
	if _, ok := d["total_prompt"]; ok {
		s += " · total " + humanN(f("total_prompt")) + " in, " + humanN(f("total_completion")) + " out"
	}
	return s
}

// scope is the timeline of the main agent or of one subagent slot.
type scope struct {
	lines []*TranscriptLine
	calls map[string]*TranscriptLine
	r     *TranscriptLine // reasoning line of the current turn
	rMs   float64
	owner *TranscriptLine // spawn_agent row of a subagent scope
}

func newScope() *scope { return &scope{calls: map[string]*TranscriptLine{}} }

func (sc *scope) add(l TranscriptLine) *TranscriptLine {
	p := &l
	sc.lines = append(sc.lines, p)
	return p
}

// row finds the tool row for a call id. fresh starts a new row when the id
// already has a result (providers may reuse ids across turns); a record
// without an id pairs with the oldest unfinished row of that tool.
func (sc *scope) row(id, name, tm string, fresh bool) *TranscriptLine {
	var ex *TranscriptLine
	if id != "" {
		ex = sc.calls[id]
	} else if name != "" && !fresh {
		for _, l := range sc.lines {
			if l.Kind == "tool" && !l.HasResult && l.Tool == name {
				ex = l
				break
			}
		}
	}
	if ex != nil && !(fresh && ex.HasResult) {
		return ex
	}
	p := sc.add(TranscriptLine{Time: tm, Event: "tool", Kind: "tool"})
	if id != "" {
		sc.calls[id] = p
	}
	return p
}

func transcriptLines(b []byte) []TranscriptLine {
	top := newScope()
	subs := map[string]*scope{}
	var all []*scope
	for _, l := range strings.Split(string(b), "\n") {
		if l == "" {
			continue
		}
		var x struct {
			Ts    int64
			Event string
			Data  map[string]any
		}
		if json.Unmarshal([]byte(l), &x) != nil {
			continue
		}
		tm := time.UnixMilli(x.Ts).Format("15:04:05")
		str := func(k string) string { v, _ := x.Data[k].(string); return clean(v) }
		sc := top
		if slot := str("sub"); slot != "" {
			sc = subs[slot]
			if x.Event == "sub_start" || sc == nil {
				sc = startSub(top, subs, slot, tm)
				all = append(all, sc)
			}
		}
		switch x.Event {
		case "thinking", "delta", "turn_end", "sub_start":
			continue
		case "sub_end":
			if sc.owner != nil {
				sc.owner.SubNote = str("reason")
				if n, ok := x.Data["steps"].(float64); ok {
					sc.owner.SubNote += fmt.Sprintf(", %d steps", int(n))
				}
			}
		case "user":
			sc.r, sc.rMs = nil, 0
			sc.add(TranscriptLine{Time: tm, Event: "user", Kind: "user", Text: str("text")})
		case "assistant":
			if t := str("text"); strings.TrimSpace(t) != "" {
				sc.add(TranscriptLine{Time: tm, Event: "assistant", Kind: "assistant", Text: t})
			}
		case "usage":
			sc.add(TranscriptLine{Time: tm, Event: "usage", Kind: "usage", Text: usageText(x.Data)})
		case "tool_call":
			r := sc.row(str("id"), "", tm, true)
			r.Time, r.Tool = tm, str("name")
			args, _ := x.Data["args"].(map[string]any)
			r.Arg = argSummary(args)
			if v, ok := args["slot"].(string); ok {
				r.Slot = clean(v)
			}
		case "approval":
			r := sc.row(str("call"), "", tm, true)
			if r.Tool == "" {
				r.Tool = str("tool")
			}
			if r.Arg == "" {
				r.Arg = shorten(str("summary"), 100)
			}
			if r.Badge == "" {
				r.Badge = "awaiting approval"
			}
		case "decision":
			sc.row(str("call"), "", tm, true).Badge = badgeText(str("decision"), str("by"))
		case "tool_result":
			r := sc.row(str("id"), str("name"), tm, false)
			if r.Tool == "" {
				r.Tool = str("name")
			}
			full := str("output")
			if full == "" {
				full = str("summary")
			}
			if len(full) > maxResult {
				full = strings.ToValidUTF8(full[:maxResult], "")
				r.Note = "output truncated"
			}
			r.HasResult = true
			r.Failed = x.Data["ok"] == false
			r.Full = full
			r.First = shorten(full, 160)
		case "reasoning":
			ms, _ := x.Data["ms"].(float64)
			txt := str("text")
			if sc.r == nil {
				sc.r = sc.add(TranscriptLine{Time: tm, Event: "reasoning", Kind: "reasoning", Reasoning: true})
			} else if txt != "" && sc.r.Detail != "" {
				sc.r.Detail += "\n\n"
			}
			sc.rMs += ms
			sc.r.Detail += txt
			sc.r.Dur = reasoningDur(sc.rMs)
		default:
			var parts []string
			for _, k := range []string{"id", "class", "tool", "name", "summary", "reason", "text", "error"} {
				if v, ok := x.Data[k]; ok && fmt.Sprint(v) != "" {
					parts = append(parts, k+"="+fmt.Sprint(v))
				}
			}
			sc.add(TranscriptLine{Time: tm, Event: x.Event, Kind: "event", Text: clean(strings.Join(parts, " "))})
		}
	}
	for _, sc := range all {
		sc.owner.Children = sc.lines
	}
	out := make([]TranscriptLine, len(top.lines))
	for i, p := range top.lines {
		out[i] = *p
	}
	return out
}

// startSub opens the timeline of a subagent slot under the oldest
// spawn_agent row still running without one; a record whose start was
// lost gets a row of its own.
func startSub(top *scope, subs map[string]*scope, slot, tm string) *scope {
	var own *TranscriptLine
	for _, l := range top.lines {
		if l.Tool == "spawn_agent" && !l.HasResult && l.SubSlot == "" {
			own = l
			break
		}
	}
	if own == nil {
		own = top.add(TranscriptLine{Time: tm, Event: "tool", Kind: "tool", Tool: "spawn_agent"})
	}
	own.SubSlot = slot
	if own.Slot == "" {
		own.Slot = slot
	}
	sc := newScope()
	sc.owner = own
	subs[slot] = sc
	return sc
}

// rich renders chat text: newlines kept (by CSS), `code` and ``` fences as
// <code>/<pre>. Everything is escaped first; no raw HTML passes through.
func rich(s string) template.HTML {
	var b strings.Builder
	for i, seg := range strings.Split(s, "```") {
		if i%2 == 1 {
			if j := strings.IndexByte(seg, '\n'); j >= 0 && !strings.ContainsAny(seg[:j], " \t") {
				seg = seg[j+1:]
			}
			b.WriteString("<pre><code>" + template.HTMLEscapeString(strings.Trim(seg, "\n")) + "</code></pre>")
			continue
		}
		parts := strings.Split(seg, "`")
		for k, part := range parts {
			e := template.HTMLEscapeString(part)
			switch {
			case k%2 == 0:
				b.WriteString(e)
			case k == len(parts)-1 || part == "" || strings.Contains(part, "\n"):
				b.WriteString("`" + e) // unpaired backtick stays literal
			default:
				b.WriteString("<code>" + e + "</code>")
			}
		}
	}
	return template.HTML(b.String())
}

// PoolSlot is what the transcript says about one cell slot.
type PoolSlot struct {
	Slot  string
	State string
	Last  string // last command exit or result line
	Files string // files changed, when a result said so
}

var (
	spawnRe  = regexp.MustCompile(`slot: (s\d+), files changed: (\d+)`)
	listRe   = regexp.MustCompile(`(?m)^(s\d+) (\S+)(?: disk=\S+)?(?: last exit=(\S+))?`)
	stoppedR = regexp.MustCompile(`^subagent (s\d+): stopped: (\S+)`)
)

// poolSlots derives the slots from cell_* and spawn_agent rows, subagent
// timelines included, in order of first appearance.
func poolSlots(lines []TranscriptLine) []PoolSlot {
	idx := map[string]int{}
	var out []PoolSlot
	get := func(n string) *PoolSlot {
		if i, ok := idx[n]; ok {
			return &out[i]
		}
		idx[n] = len(out)
		out = append(out, PoolSlot{Slot: n})
		return &out[len(out)-1]
	}
	var walk func(ls []*TranscriptLine)
	walk = func(ls []*TranscriptLine) {
		for _, l := range ls {
			if l.Kind != "tool" {
				continue
			}
			first := strings.SplitN(l.Full, "\n", 2)[0]
			switch l.Tool {
			case "cell_exec":
				if l.Slot != "" {
					s := get(l.Slot)
					s.State = "active"
					if l.HasResult {
						s.Last = shorten(first, 60)
					}
				}
			case "cell_stop", "cell_reset", "cell_diff", "cell_merge":
				if l.Slot == "" {
					break
				}
				s := get(l.Slot)
				s.State = map[string]string{"cell_stop": "stopped", "cell_reset": "reset", "cell_diff": "diffed", "cell_merge": "merged"}[l.Tool]
				if l.Tool == "cell_reset" {
					s.Files = ""
				}
				if l.Tool == "cell_merge" && l.HasResult {
					s.Last = shorten(first, 60)
				}
			case "cell_list":
				for _, m := range listRe.FindAllStringSubmatch(l.Full, -1) {
					s := get(m[1])
					s.State = m[2]
					if m[3] != "" {
						s.Last = "exit " + m[3]
					}
				}
			case "spawn_agent":
				slot := l.SubSlot
				if m := stoppedR.FindStringSubmatch(l.Full); m != nil {
					slot = m[1]
				}
				if m := spawnRe.FindStringSubmatch(l.Full); m != nil {
					slot = m[1]
					get(slot).Files = m[2]
				}
				if slot != "" {
					s := get(slot)
					s.State = "subagent"
					if l.SubNote != "" {
						s.State = "subagent: " + l.SubNote
					}
				}
			}
			walk(l.Children)
		}
	}
	top := make([]*TranscriptLine, len(lines))
	for i := range lines {
		top[i] = &lines[i]
	}
	walk(top)
	return out
}
