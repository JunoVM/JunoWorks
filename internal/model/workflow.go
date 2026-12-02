// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package model

import (
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

const maxSteps = 64

func absPath(what, p string) error {
	if p == "" || !filepath.IsAbs(p) || strings.ContainsAny(p, "\x00\n") {
		return fmt.Errorf("%s must be an absolute path", what)
	}
	return nil
}

// SplitArgs splits s like a minimal shell: whitespace separates words, single
// and double quotes group, backslash escapes outside single quotes. No
// expansion of any kind happens.
func SplitArgs(s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	in := false
	var q rune
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case q == '\'':
			if c == '\'' {
				q = 0
			} else {
				cur.WriteRune(c)
			}
		case q == '"':
			switch {
			case c == '"':
				q = 0
			case c == '\\' && i+1 < len(rs) && (rs[i+1] == '"' || rs[i+1] == '\\'):
				i++
				cur.WriteRune(rs[i])
			default:
				cur.WriteRune(c)
			}
		case c == '\'' || c == '"':
			q, in = c, true
		case c == '\\':
			if i+1 >= len(rs) {
				return nil, fmt.Errorf("trailing backslash")
			}
			i++
			cur.WriteRune(rs[i])
			in = true
		case c == ' ' || c == '\t':
			if in {
				out = append(out, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteRune(c)
			in = true
		}
	}
	if q != 0 {
		return nil, fmt.Errorf("unterminated quote")
	}
	if in {
		out = append(out, cur.String())
	}
	return out, nil
}

// options the executor owns; a user cannot pass them.
var reserved = map[string]bool{
	"--name": true, "-d": true, "--detach": true, "--json": true, "-t": true,
	"--tty": true, "--": true,
}

// CheckOption parses one juno run option (flag plus value) and returns its
// words. A route header may only name a declared secret.
func CheckOption(opt string, secrets []string) ([]string, error) {
	w, err := SplitArgs(opt)
	if err != nil {
		return nil, fmt.Errorf("option %q: %v", opt, err)
	}
	if len(w) == 0 || !strings.HasPrefix(w[0], "-") {
		return nil, fmt.Errorf("option %q must start with a flag", opt)
	}
	for _, x := range w {
		if strings.ContainsRune(x, 0) {
			return nil, fmt.Errorf("option %q has a NUL", opt)
		}
	}
	flag := w[0]
	if i := strings.IndexByte(flag, '='); i > 0 {
		flag = flag[:i]
	}
	if reserved[flag] {
		return nil, fmt.Errorf("option %s is set by junoworks", flag)
	}
	if flag == "--egress-route-header" {
		v := strings.Join(w[1:], "")
		if i := strings.IndexByte(w[0], '='); i > 0 {
			v = w[0][i+1:]
		}
		i := strings.LastIndex(v, "=secret:")
		if i < 0 {
			return nil, fmt.Errorf("option %q: want NAME:Header=secret:SECRET", opt)
		}
		name := v[i+len("=secret:"):]
		ok := false
		for _, s := range secrets {
			ok = ok || s == name
		}
		if !ok {
			return nil, fmt.Errorf("option %q: secret %q is not declared by the project", opt, name)
		}
	}
	return w, nil
}

func splitList(v string) []string {
	var out []string
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

type rawStep struct {
	Step
	seen map[string]bool
	line int
}

// ParseWorkflow reads the workflow text format (docs/workflows.md) and
// validates it. The project is not looked up here.
func ParseWorkflow(text string) (*Workflow, error) {
	w := &Workflow{Text: text}
	var cur *rawStep
	var steps []*rawStep
	top := map[string]bool{}
	for n, line := range strings.Split(text, "\n") {
		ln := n + 1
		line = strings.TrimRight(line, "\r")
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if strings.HasPrefix(t, "[") {
			if !strings.HasSuffix(t, "]") {
				return nil, fmt.Errorf("line %d: bad section header", ln)
			}
			f := strings.Fields(t[1 : len(t)-1])
			if len(f) != 2 || f[0] != "step" {
				return nil, fmt.Errorf("line %d: want [step NAME]", ln)
			}
			if !ValidStep(f[1]) {
				return nil, fmt.Errorf("line %d: bad step name %q (letters, digits, _ -, up to 32)", ln, f[1])
			}
			cur = &rawStep{Step: Step{Name: f[1], Kind: KindCell}, seen: map[string]bool{}, line: ln}
			steps = append(steps, cur)
			continue
		}
		i := strings.IndexByte(t, '=')
		if i < 0 {
			return nil, fmt.Errorf("line %d: want key = value", ln)
		}
		k, v := strings.TrimSpace(t[:i]), strings.TrimSpace(t[i+1:])
		if cur == nil {
			if top[k] {
				return nil, fmt.Errorf("line %d: duplicate key %s", ln, k)
			}
			top[k] = true
			switch k {
			case "name":
				w.Name = v
			case "project":
				w.Project = v
			case "description":
				w.Description = v
			default:
				return nil, fmt.Errorf("line %d: unknown key %q before the first step", ln, k)
			}
			continue
		}
		repeat := k == "option" || k == "env"
		if cur.seen[k] && !repeat {
			return nil, fmt.Errorf("line %d: duplicate key %s", ln, k)
		}
		cur.seen[k] = true
		var err error
		switch k {
		case "kind":
			switch v {
			case KindCell, KindApproval, KindAgent:
				cur.Kind = v
			case KindSnapshot, KindFork:
				cur.Kind = v
			default:
				return nil, fmt.Errorf("line %d: unknown step kind %q", ln, v)
			}
		case "run":
			cur.Argv, err = SplitArgs(v)
		case "option":
			cur.Options = append(cur.Options, v)
		case "env":
			if i := strings.IndexByte(v, '='); i < 1 || strings.ContainsAny(v[:i], " \t") {
				err = fmt.Errorf("want NAME=value")
			}
			cur.Env = append(cur.Env, v)
		case "timeout":
			cur.Timeout, err = strconv.Atoi(v)
			if err == nil && (cur.Timeout < 0 || cur.Timeout > 86400) {
				err = fmt.Errorf("out of range 0..86400")
			}
		case "artifacts":
			cur.Artifacts = splitList(v)
		case "after":
			cur.After = splitList(v)
		case "message":
			cur.Message = v
		case "prompt":
			cur.Prompt = strings.ReplaceAll(v, `\n`, "\n")
		case "of":
			cur.Of = v
		case "tag":
			cur.Tag = v
		case "from":
			cur.From = v
		case "variant":
			if !ValidStep(v) {
				err = fmt.Errorf("bad variant label (letters, digits, _ -, up to 32)")
			}
			cur.Variant = v
		default:
			return nil, fmt.Errorf("line %d: unknown key %q", ln, k)
		}
		if err != nil {
			return nil, fmt.Errorf("line %d: %s: %v", ln, k, err)
		}
	}
	for _, s := range steps {
		w.Steps = append(w.Steps, s.Step)
	}
	if err := w.Validate(); err != nil {
		return nil, err
	}
	return w, nil
}

// Validate checks names, step contents, references and cycles.
func (w *Workflow) Validate() error {
	if !ValidName(w.Name) {
		return fmt.Errorf("bad workflow name %q (letters, digits, . _ -, up to 48)", w.Name)
	}
	if !ValidName(w.Project) {
		return fmt.Errorf("bad or missing project %q", w.Project)
	}
	if len(w.Steps) == 0 {
		return fmt.Errorf("workflow has no steps")
	}
	if len(w.Steps) > maxSteps {
		return fmt.Errorf("too many steps (max %d)", maxSteps)
	}
	idx := map[string]int{}
	for i, s := range w.Steps {
		if !ValidStep(s.Name) {
			return fmt.Errorf("bad step name %q", s.Name)
		}
		if _, dup := idx[s.Name]; dup {
			return fmt.Errorf("duplicate step %q", s.Name)
		}
		idx[s.Name] = i
	}
	for _, s := range w.Steps {
		if (s.Of != "" && s.Kind != KindSnapshot) || (s.Tag != "" && s.Kind != KindSnapshot) ||
			(s.From != "" && s.Kind != KindFork) {
			return fmt.Errorf("step %s: of/tag belong to snapshot steps and from to fork steps", s.Name)
		}
		if s.Variant != "" && (s.Kind == KindApproval || s.Kind == KindSnapshot) {
			return fmt.Errorf("step %s: variant is for cell, fork and agent steps", s.Name)
		}
		switch s.Kind {
		case KindCell:
			if len(s.Argv) == 0 {
				return fmt.Errorf("step %s: cell step needs run = ...", s.Name)
			}
			for _, o := range s.Options {
				if _, err := CheckOption(o, nil); err != nil && !strings.Contains(err.Error(), "not declared") {
					return fmt.Errorf("step %s: %v", s.Name, err)
				}
			}
			for _, a := range s.Artifacts {
				if err := checkGlob(a); err != nil {
					return fmt.Errorf("step %s: artifacts %q: %v", s.Name, a, err)
				}
			}
		case KindApproval:
			if len(s.Argv) > 0 || len(s.Options) > 0 || len(s.Artifacts) > 0 || s.Timeout != 0 {
				return fmt.Errorf("step %s: approval step takes only after and message", s.Name)
			}
		case KindAgent:
			if strings.TrimSpace(s.Prompt) == "" || len(s.Prompt) > MaxPrompt {
				return fmt.Errorf("step %s: agent step needs prompt = ... (1..%d bytes)", s.Name, MaxPrompt)
			}
			if len(s.Argv) > 0 || len(s.Options) > 0 || len(s.Env) > 0 || len(s.Artifacts) > 0 {
				return fmt.Errorf("step %s: agent step takes only after, prompt and timeout", s.Name)
			}
		case KindSnapshot:
			if len(s.Argv) > 0 || len(s.Options) > 0 || len(s.Env) > 0 || len(s.Artifacts) > 0 || s.Timeout != 0 || s.Prompt != "" {
				return fmt.Errorf("step %s: snapshot step takes only after, of and tag", s.Name)
			}
			if err := needAfter(w, idx, s, "of", s.Of, KindCell); err != nil {
				return err
			}
			if s.Tag != "" && !ValidStep(s.Tag) {
				return fmt.Errorf("step %s: bad tag %q (letters, digits, _ -, up to 32)", s.Name, s.Tag)
			}
		case KindFork:
			if len(s.Argv) == 0 {
				return fmt.Errorf("step %s: fork step needs run = ...", s.Name)
			}
			if s.Prompt != "" {
				return fmt.Errorf("step %s: fork step takes no prompt", s.Name)
			}
			if err := needAfter(w, idx, s, "from", s.From, KindSnapshot); err != nil {
				return err
			}
			for _, o := range s.Options {
				if _, err := CheckOption(o, nil); err != nil && !strings.Contains(err.Error(), "not declared") {
					return fmt.Errorf("step %s: %v", s.Name, err)
				}
			}
			for _, a := range s.Artifacts {
				if err := checkGlob(a); err != nil {
					return fmt.Errorf("step %s: artifacts %q: %v", s.Name, a, err)
				}
			}
		default:
			return fmt.Errorf("step %s: unknown kind %q", s.Name, s.Kind)
		}
		for _, a := range s.After {
			if _, ok := idx[a]; !ok {
				return fmt.Errorf("step %s: after refers to unknown step %q", s.Name, a)
			}
			if a == s.Name {
				return fmt.Errorf("step %s: depends on itself", s.Name)
			}
		}
	}
	// Variants share the project workspace: equal artifact paths would
	// collect the same files for both.
	owner := map[string]string{}
	for _, s := range w.Steps {
		if s.Variant == "" {
			continue
		}
		for _, a := range s.Artifacts {
			a = path.Clean(a)
			if o, dup := owner[a]; dup {
				return fmt.Errorf("step %s: artifacts %q is also collected by variant step %s; give each variant its own path", s.Name, a, o)
			}
			owner[a] = s.Name
		}
	}
	// Kahn: whatever is left has a cycle.
	deg := make([]int, len(w.Steps))
	for i, s := range w.Steps {
		deg[i] = len(dedup(s.After))
	}
	done := 0
	queue := []int{}
	for i, d := range deg {
		if d == 0 {
			queue = append(queue, i)
		}
	}
	for len(queue) > 0 {
		i := queue[0]
		queue = queue[1:]
		done++
		for j, s := range w.Steps {
			for _, a := range dedup(s.After) {
				if a == w.Steps[i].Name {
					if deg[j]--; deg[j] == 0 {
						queue = append(queue, j)
					}
				}
			}
		}
	}
	if done != len(w.Steps) {
		var left []string
		for i, d := range deg {
			if d > 0 {
				left = append(left, w.Steps[i].Name)
			}
		}
		return fmt.Errorf("dependency cycle among steps: %s", strings.Join(left, ", "))
	}
	return nil
}

// needAfter checks that key names a step of the given kind that s waits for.
func needAfter(w *Workflow, idx map[string]int, s Step, key, ref, kind string) error {
	i, ok := idx[ref]
	if ref == "" || !ok {
		return fmt.Errorf("step %s: %s = STEP is required and must name a step", s.Name, key)
	}
	if w.Steps[i].Kind != kind {
		return fmt.Errorf("step %s: %s must name a %s step", s.Name, key, kind)
	}
	for _, a := range s.After {
		if a == ref {
			return nil
		}
	}
	return fmt.Errorf("step %s: %s %q must also be listed in after", s.Name, key, ref)
}

func dedup(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func checkGlob(p string) error {
	if strings.ContainsAny(p, "\x00\n") || path.IsAbs(p) || !fs.ValidPath(p) {
		return fmt.Errorf("must be a relative path inside the workspace")
	}
	if _, err := path.Match(p, "x"); err != nil {
		return err
	}
	return nil
}
