// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package supervisor

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A fake daemon that records its start and exits at once is restarted;
// Stop ends a long-running one.
func TestRestartAndStop(t *testing.T) {
	d := t.TempDir()
	log := filepath.Join(d, "starts")
	bin := filepath.Join(d, "fake.sh")
	os.WriteFile(bin, []byte("#!/bin/sh\necho x >> "+log+"\n[ \"$(wc -l < "+log+")\" -ge 3 ] && exec sleep 60\nexit 1\n"), 0o755)
	s := &Supervisor{Bin: bin, MinWait: 10 * time.Millisecond, MaxWait: 20 * time.Millisecond, Grace: time.Second}
	if _, err := s.Start("u", filepath.Join(d, "u"), nil); err != nil {
		t.Fatal(err)
	}
	var pid int
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if pid = s.PID("u"); pid != 0 {
			if b, _ := os.ReadFile(log); strings.Count(string(b), "x") >= 3 {
				break
			}
		}
	}
	if b, _ := os.ReadFile(log); strings.Count(string(b), "x") < 3 {
		t.Fatalf("starts: %q", b)
	}
	s.Stop()
	if err := syscallKill0(pid); err == nil {
		t.Fatal("daemon still alive")
	}
	if _, err := s.Start("v", filepath.Join(d, "v"), nil); err == nil {
		t.Fatal("start after stop")
	}
}

func syscallKill0(pid int) error {
	p, _ := os.FindProcess(pid)
	return p.Signal(syscall0)
}

var syscall0 = syscall.Signal(0)
