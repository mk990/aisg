package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProfileLifecycle(t *testing.T) {
	s := store{t.TempDir()}
	if err := s.add("codex", "work"); err != nil {
		t.Fatal(err)
	}
	if err := s.add("codex", "work"); !errors.Is(err, errProfileExists) {
		t.Fatal("duplicate accepted", err)
	}
	_, guard, err := s.lockProfile("codex", "work", true)
	if err != nil {
		t.Fatal(err)
	}
	defer guard.Close()
	if _, other, err := s.lockProfile("codex", "work", true); !errors.Is(err, errProfileInUse) {
		if other != nil {
			other.Close()
		}
		t.Fatal("second lock", err)
	}
	if _, err := s.backupProfiles(); err == nil {
		t.Fatal("backed up active profile")
	}
	if err := guard.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := s.backupProfiles()
	if err != nil || !b.valid() {
		t.Fatal("backup", err)
	}
	dest := store{t.TempDir()}
	if n, err := dest.restoreProfiles(b, "test"); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	data, err := dest.readIndex()
	if err != nil || data.Defaults["codex"] != "work" {
		t.Fatal(data, err)
	}
	if _, err := dest.restoreProfiles(b, "test"); err == nil {
		t.Fatal("overwrote profile")
	}
}

func TestInvalidIndex(t *testing.T) {
	for _, names := range [][]string{{"../work"}, {"a", "a"}, {"unknown"}} {
		data := index{1, map[string][]string{"claude": {}, "codex": names}, map[string]string{"codex": "a"}}
		if !errors.Is(data.validate(), errInvalidIndex) {
			t.Fatal(names)
		}
	}
}

func TestPickerKeys(t *testing.T) {
	output, err := os.CreateTemp(t.TempDir(), "menu")
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	for keys, want := range map[string]string{"\r": "work", "\x1b[B\r": "home", "\x1b[A\r": "home", "1\r": "home", "homx\x7fe\r": "home", "bad\rwork\r": "work", "\x03": "", "q\r": ""} {
		a := app{err: output, input: bufio.NewReader(strings.NewReader(keys))}
		got, err := a.pickRaw([]string{"home", "work"}, "choose", "work")
		if got != want || (want == "" && !errors.Is(err, cancelled)) || (want != "" && err != nil) {
			t.Errorf("%q: %q %v", keys, got, err)
		}
	}
}

func TestReportsAndCompletions(t *testing.T) {
	root := t.TempDir()
	t.Setenv("AIS_HOME", root)
	t.Setenv("PATH", t.TempDir())
	run := func(code int, args ...string) string {
		t.Helper()
		req, err := parse(args)
		if err != nil {
			t.Fatal(err)
		}
		f, err := os.CreateTemp(t.TempDir(), "out")
		if err != nil {
			t.Fatal(err)
		}
		got, err := (app{out: f}).run(req)
		f.Close()
		if err != nil || got != code {
			t.Fatalf("%v: %d %v", args, got, err)
		}
		raw, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	run(0, "add", "codex", "work", "--no-login")
	for _, cmd := range []string{"list", "status"} {
		raw := run(0, cmd, "--json")
		if !json.Valid([]byte(raw)) || !strings.Contains(raw, "work") {
			t.Fatal(raw)
		}
	}
	var report struct {
		Providers map[string]*string
		Storage   string
		Go        string
	}
	raw := run(1, "doctor", "--json")
	if json.Unmarshal([]byte(raw), &report) != nil || report.Storage != root || report.Go == "" || len(report.Providers) != len(providers) || report.Providers["codex"] != nil {
		t.Fatal(raw)
	}
	for _, shell := range []string{"bash", "fish", "zsh"} {
		if !strings.Contains(run(0, "completion", shell), "__complete") {
			t.Fatal(shell)
		}
	}
	if got := run(0, "__complete", "words", "codex", "--profile"); got != "work\n" {
		t.Fatal(got)
	}
	if got := run(0, "__complete", "words", "codex", "--"); got != "" {
		t.Fatal(got)
	}
	if got := run(0, "__complete", "words", "doctor"); !strings.Contains(got, "--json") {
		t.Fatal(got)
	}
	if _, err := parse([]string{"completion", "unsupported"}); err == nil {
		t.Fatal("invalid shell accepted")
	}
	if err := os.WriteFile(filepath.Join(root, "profiles.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := (store{root}).readIndex(); !errors.Is(err, errInvalidIndex) {
		t.Fatal(err)
	}
}
