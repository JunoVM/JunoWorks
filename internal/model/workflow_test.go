// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package model

import (
	"strings"
	"testing"
)

const base = "name = w\nproject = p\n"

func TestParseOK(t *testing.T) {
	w, err := ParseWorkflow(base + `
[step a]
run = echo "hi there" 'x y'
option = --mem 1G
timeout = 5
artifacts = out/*.txt, dist
[step b]
after = a
run = true
[step gate]
kind = approval
after = a, b
message = ship?
`)
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Steps) != 3 || w.Steps[0].Argv[1] != "hi there" || w.Steps[0].Argv[2] != "x y" {
		t.Fatalf("%+v", w.Steps)
	}
	if len(w.Steps[0].Artifacts) != 2 || w.Steps[2].Kind != KindApproval {
		t.Fatalf("%+v", w.Steps)
	}
}

func TestParseErrors(t *testing.T) {
	cases := map[string]string{
		"cycle":           "[step a]\nrun = x\nafter = b\n[step b]\nrun = x\nafter = a\n",
		"self":            "[step a]\nrun = x\nafter = a\n",
		"unknown":         "[step a]\nrun = x\nafter = zz\n",
		"agent":           "[step a]\nkind = agent\n",
		"agentrun":        "[step a]\nkind = agent\nprompt = x\nrun = ls\n",
		"snapshot":        "[step a]\nkind = snapshot\n",
		"snapnoafter":     "[step a]\nrun = x\n[step s]\nkind = snapshot\nof = a\n",
		"snapofapproval":  "[step a]\nkind = approval\n[step s]\nkind = snapshot\nof = a\nafter = a\n",
		"forknofrom":      "[step a]\nrun = x\n[step f]\nkind = fork\nrun = y\nafter = a\n",
		"forkofcell":      "[step a]\nrun = x\n[step f]\nkind = fork\nrun = y\nfrom = a\nafter = a\n",
		"forknorun":       "[step a]\nrun = x\n[step s]\nkind = snapshot\nof = a\nafter = a\n[step f]\nkind = fork\nfrom = s\nafter = s\n",
		"ofoncell":        "[step a]\nrun = x\nof = a\n",
		"variantapproval": "[step a]\nkind = approval\nvariant = v\n",
		"variantart":      "[step a]\nrun = x\nvariant = v1\nartifacts = out/*\n[step b]\nrun = y\nvariant = v2\nartifacts = out/*\n",
		"dup":             "[step a]\nrun = x\n[step a]\nrun = y\n",
		"norun":           "[step a]\nkind = cell\n",
		"badkey":          "[step a]\nrun = x\nbogus = 1\n",
		"badname":         "[step a/b]\nrun = x\n",
		"abs":             "[step a]\nrun = x\nartifacts = /etc/passwd\n",
		"dotdot":          "[step a]\nrun = x\nartifacts = ../x\n",
		"reserved":        "[step a]\nrun = x\noption = --name foo\n",
		"quote":           "[step a]\nrun = echo 'x\n",
		"nosteps":         "",
	}
	for n, body := range cases {
		if _, err := ParseWorkflow(base + body); err == nil {
			t.Errorf("%s: accepted", n)
		}
	}
	if _, err := ParseWorkflow(base + "[step a]\nkind = agent\nprompt = do it\n"); err != nil {
		t.Fatalf("agent step: %v", err)
	}
	_, err := ParseWorkflow(base + "[step a]\nkind = snapshot\n")
	if err == nil || !strings.Contains(err.Error(), "of = STEP") {
		t.Fatalf("snapshot error: %v", err)
	}
	_, err = ParseWorkflow(base + "[step a]\nrun = x\nafter = b\n[step b]\nrun = x\nafter = a\n")
	if err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("cycle error: %v", err)
	}
}

func TestSecretOption(t *testing.T) {
	o := "--egress-route-header api:Authorization=secret:KEY"
	if _, err := CheckOption(o, nil); err == nil {
		t.Fatal("undeclared secret accepted")
	}
	if _, err := CheckOption(o, []string{"KEY"}); err != nil {
		t.Fatal(err)
	}
}

func TestParseVariants(t *testing.T) {
	w, err := ParseWorkflow(base + `
[step build]
run = make
[step snap]
kind = snapshot
of = build
tag = built
after = build
[step v1]
kind = fork
from = snap
after = snap
variant = fast
run = ./try 1
artifacts = out/v1/*
[step v2]
kind = fork
from = snap
after = snap
variant = slow
run = ./try 2
[step ai]
kind = agent
prompt = fix it
after = snap
variant = agent
`)
	if err != nil {
		t.Fatal(err)
	}
	if w.Steps[1].Kind != KindSnapshot || w.Steps[1].Of != "build" || w.Steps[1].Tag != "built" ||
		w.Steps[2].From != "snap" || w.Steps[2].Variant != "fast" || w.Steps[3].Variant != "slow" {
		t.Fatalf("%+v", w.Steps)
	}
}

func TestVariantArtifactsDistinct(t *testing.T) {
	ok := "name = w\nproject = p\n[step a]\nrun = x\nvariant = v1\nartifacts = out/a/*\n[step b]\nrun = y\nvariant = v2\nartifacts = out/b/*\n"
	if _, err := ParseWorkflow(ok); err != nil {
		t.Fatal(err)
	}
	same := "name = w\nproject = p\n[step a]\nrun = x\nartifacts = out/*\n[step b]\nrun = y\nartifacts = out/*\n"
	if _, err := ParseWorkflow(same); err != nil {
		t.Fatalf("non-variant steps may share paths: %v", err)
	}
}
