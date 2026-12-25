package main

import (
	_ "embed"
	"fmt"
	"slices"
	"strings"
)

//go:embed completions/_aisg
var zshCompletion string

func (a app) completeProfiles(provider string) error {
	s, err := locateStore()
	if err != nil {
		return err
	}
	data, err := s.readIndex()
	if err != nil {
		return err
	}
	for _, name := range data.Profiles[provider] {
		if _, err := fmt.Fprintln(a.out, name); err != nil {
			return err
		}
	}
	return nil
}

//go:embed completions/aisg.bash
var bashCompletion string

//go:embed completions/aisg.fish
var fishCompletion string

var completions = map[string]string{"zsh": zshCompletion, "bash": bashCompletion, "fish": fishCompletion}

// words contains completed tokens only. The shell filters by the current prefix.
func (a app) completeWords(words []string) error {
	emit := func(values ...string) error {
		for _, v := range values {
			if _, err := fmt.Fprintln(a.out, v); err != nil {
				return err
			}
		}
		return nil
	}
	if len(words) == 0 {
		return emit(append([]string{"add", "login", "import", "remove", "switch", "passwd", "encrypt", "backup", "restore", "list", "status", "doctor", "completion", "help", "--help", "--version"}, providers...)...)
	}
	cmd := words[0]
	args := words[1:]
	switch cmd {
	case "list", "status", "doctor":
		if len(args) == 0 {
			return emit("--json", "--help")
		}
	case "completion":
		if len(args) == 0 {
			return emit("bash", "fish", "zsh")
		}
	case "add", "import", "login", "switch", "remove", "encrypt", "passwd":
		var positional []string
		for _, arg := range args {
			if !strings.HasPrefix(arg, "-") {
				positional = append(positional, arg)
			}
		}
		if len(positional) == 0 {
			return emit(providers...)
		}
		provider := positional[0]
		if !slices.Contains(providers, provider) {
			return nil
		}
		if len(positional) == 1 && cmd != "add" && cmd != "import" {
			if err := a.completeProfiles(provider); err != nil {
				return err
			}
		}
		if cmd == "remove" && !slices.Contains(args, "--yes") {
			return emit("--yes")
		}
		if cmd == "add" && !slices.Contains(args, "--no-login") {
			if err := emit("--no-login"); err != nil {
				return err
			}
		}
		if cmd == "login" || cmd == "add" {
			if provider == "claude" && !slices.Contains(args, "--paste") {
				return emit("--paste")
			}
			if provider == "codex" && !slices.Contains(args, "--device") && !slices.Contains(args, "--device-code") {
				return emit("--device-code", "--device")
			}
		}
	default:
		if slices.Contains(providers, cmd) {
			if len(args) == 0 {
				if err := emit("--profile", "--pick", "--"); err != nil {
					return err
				}
			}
			if len(args) == 0 || slices.Equal(args, []string{"--profile"}) {
				return a.completeProfiles(cmd)
			}
		}
	}
	return nil
}
