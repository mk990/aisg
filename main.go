package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

var version string

func init() {
	if version != "" {
		return
	}
	version = "devel"
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		version = strings.TrimPrefix(info.Main.Version, "v")
	}
}

const usage = `Usage: aisg [command]

  aisg                                Pick a provider and profile, then launch
  aisg add PROVIDER NAME [OPTIONS]    Create a profile and sign in
  aisg login PROVIDER NAME [OPTIONS]  Sign in again
  aisg import PROVIDER NAME           Save the current local CLI login
  aisg remove PROVIDER NAME [--yes]   Delete a profile and its local data
  aisg switch PROVIDER [NAME]         Set a default profile
  aisg list [--json]                  List profiles and defaults
  aisg status [--json]                Show local credential and recovery status
  aisg passwd PROVIDER NAME           Change a profile's encryption password
  aisg backup FILE                    Save profiles to a password-encrypted file
  aisg restore FILE                   Restore profiles from a backup
  aisg encrypt PROVIDER NAME          Encrypt existing credentials without launching
  aisg doctor [--json]               Check installed CLIs and storage
  aisg completion zsh|bash|fish      Print shell completion
  aisg PROVIDER [NAME | --profile NAME | --pick] [-- PROVIDER_ARGS...]
  aisg --version

Providers: claude, codex, opencode, agy
Login options: --paste (Claude), --device-code (Codex, alias: --device)
Add also supports --no-login.

Codex device sign-in: aisg login codex NAME --device-code
`

var cancelled = errors.New("cancelled")

type app struct {
	in, out, err *os.File
	input        *bufio.Reader
}

type request struct {
	action
	pick, json, noLogin, yes bool
	file, shell              string
}

func parse(args []string) (request, error) {
	var req request
	if len(args) == 0 {
		return req, nil
	}
	req.command = args[0]
	args = args[1:]
	switch req.command {
	case "claude", "codex", "opencode", "agy":
		req.provider, req.command = req.command, "launch"
		for len(args) != 0 {
			arg := args[0]
			args = args[1:]
			switch {
			case arg == "--":
				req.args = args
				return req, nil
			case arg == "--pick":
				req.pick = true
			case arg == "--profile":
				if len(args) == 0 || !profileName.MatchString(args[0]) {
					return req, errors.New("--profile requires a valid profile name")
				}
				req.name, args = args[0], args[1:]
			case strings.HasPrefix(arg, "--profile="):
				req.name = strings.TrimPrefix(arg, "--profile=")
				if !profileName.MatchString(req.name) {
					return req, errors.New("--profile requires a valid profile name")
				}
			case strings.HasPrefix(arg, "-"):
				return req, fmt.Errorf("unknown option %q; pass provider options after --", arg)
			default:
				if req.name != "" || req.pick {
					req.args = append([]string{arg}, args...)
					return req, nil
				}
				if !profileName.MatchString(arg) {
					return req, fmt.Errorf("invalid profile name %q; pass provider arguments after --", arg)
				}
				req.name = arg
				if len(args) > 0 && args[0] == "--" {
					args = args[1:]
				}
				req.args = args
				return req, nil
			}
		}
	case "add", "login", "import", "remove", "switch", "encrypt", "passwd":
		var positional []string
		for _, arg := range args {
			login := req.command == "add" || req.command == "login"
			switch {
			case (arg == "--device-code" || arg == "--device") && login:
				req.device = true
			case arg == "--paste" && login:
				req.paste = true
			case arg == "--no-login" && req.command == "add":
				req.noLogin = true
			case arg == "--yes" && req.command == "remove":
				req.yes = true
			case arg == "-h" || arg == "--help":
				req.command = "help"
				return req, nil
			case strings.HasPrefix(arg, "-"):
				return req, fmt.Errorf("unknown option %q", arg)
			default:
				positional = append(positional, arg)
			}
		}
		if len(positional) == 1 && req.command == "switch" {
			req.pick = true
		} else if len(positional) != 2 {
			return req, fmt.Errorf("usage: aisg %s PROVIDER NAME", req.command)
		}
		req.provider = positional[0]
		if !slices.Contains(providers, req.provider) {
			return req, fmt.Errorf("provider must be one of %s", strings.Join(providers, ", "))
		}
		if len(positional) == 2 {
			req.name = positional[1]
			if !profileName.MatchString(req.name) {
				return req, errors.New("profile names need 1–48 letters, numbers, underscores or hyphens and must start with a letter or number")
			}
		}
		if req.device && req.provider != "codex" {
			return req, errors.New("--device-code is only for Codex")
		}
		if req.paste && req.provider != "claude" {
			return req, errors.New("--paste is only for Claude")
		}
	case "completion":
		if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
			req.command = "help"
		} else if len(args) != 1 || completions[args[0]] == "" {
			return req, errors.New("usage: aisg completion zsh|bash|fish")
		} else {
			req.shell = args[0]
		}
	case "__complete":
		if len(args) > 0 && args[0] == "words" {
			req.args = args
			return req, nil
		}
		if len(args) != 2 || args[0] != "profiles" || !slices.Contains(providers, args[1]) {
			return req, errors.New("invalid completion request")
		}
		req.provider = args[1]
	case "backup", "restore":
		if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
			req.command = "help"
		} else if len(args) != 1 || args[0] == "" {
			return req, fmt.Errorf("usage: aisg %s FILE", req.command)
		} else {
			req.file = args[0]
		}
	case "list", "status", "doctor", "--version", "help", "-h", "--help":
		if len(args) == 1 && (req.command == "list" || req.command == "status" || req.command == "doctor") && args[0] == "--json" {
			req.json = true
		} else if len(args) == 1 && (req.command == "list" || req.command == "status" || req.command == "doctor") && (args[0] == "-h" || args[0] == "--help") {
			req.command = "help"
		} else if len(args) != 0 {
			return req, fmt.Errorf("unexpected arguments for %s", req.command)
		}
	default:
		return req, fmt.Errorf("unknown command %q; run 'aisg --help'", req.command)
	}
	return req, nil
}

func (a app) choose(options []string, title, selected string) (string, error) {
	if !term.IsTerminal(int(a.in.Fd())) {
		return "", errors.New("interactive selection requires a terminal; specify a profile name")
	}
	if term.IsTerminal(int(a.err.Fd())) && os.Getenv("TERM") != "dumb" {
		return a.pick(options, title, selected)
	}
	fmt.Fprintf(a.err, "\n%s\n\n", title)
	for i, name := range options {
		marker := ""
		if name == selected {
			marker = " *"
		}
		fmt.Fprintf(a.err, "  %d. %s%s\n", i+1, name, marker)
	}
	for {
		fmt.Fprint(a.err, "\nNumber or name (q to cancel): ")
		line, err := a.input.ReadString('\n')
		if errors.Is(err, io.EOF) {
			return "", cancelled
		}
		if err != nil {
			return "", err
		}
		answer := strings.TrimSpace(line)
		if strings.EqualFold(answer, "q") {
			return "", cancelled
		}
		if slices.Contains(options, answer) {
			return answer, nil
		}
		if number, err := strconv.Atoi(answer); err == nil && number > 0 && number <= len(options) {
			return options[number-1], nil
		}
		fmt.Fprintln(a.err, "Choose one of the listed accounts.")
	}
}

func (a app) run(req request) (int, error) {
	switch req.command {
	case "help", "-h", "--help":
		fmt.Fprint(a.out, usage)
		return 0, nil
	case "--version":
		fmt.Fprintln(a.out, version)
		return 0, nil
	case "completion":
		_, err := io.WriteString(a.out, completions[req.shell])
		return 0, err
	case "__complete":
		if len(req.args) > 0 {
			return 0, a.completeWords(req.args[1:])
		}
		return 0, a.completeProfiles(req.provider)
	}
	s, err := openStore()
	if err != nil {
		return 1, err
	}
	interactiveLaunch := req.command == ""
	switch req.command {
	case "doctor":
		status := 0
		paths := make(map[string]*string)
		for _, provider := range providers {
			path, err := exec.LookPath(provider)
			if err != nil {
				paths[provider] = nil
				path, status = "not installed", 1
			} else {
				paths[provider] = &path
			}
			if !req.json {
				if _, err := fmt.Fprintf(a.out, "%-8s %s\n", provider, path); err != nil {
					return 1, err
				}
			}
		}
		if req.json {
			return status, json.NewEncoder(a.out).Encode(map[string]any{"providers": paths, "storage": s.root, "go": runtime.Version()})
		}
		_, err = fmt.Fprintf(a.out, "Storage  %s\nGo       %s\n", s.root, runtime.Version())
		return status, err
	case "add":
		if err := s.add(req.provider, req.name); err != nil {
			return 1, err
		}
		fmt.Fprintf(a.out, "Created %s/%s.\n", req.provider, req.name)
		if req.noLogin {
			return 0, nil
		}
		req.command = "login"
	case "import":
		return 0, a.importAccount(s, req.action)
	case "remove":
		if !req.yes {
			if err := a.confirmRemoval(req.provider, req.name); err != nil {
				return 1, err
			}
		}
		if err := s.remove(req.provider, req.name); err != nil {
			return 1, err
		}
		fmt.Fprintf(a.out, "Removed %s/%s.\n", req.provider, req.name)
		return 0, nil
	case "status":
		return 0, a.status(s, req.json)
	case "backup":
		return 0, a.backup(s, req.file)
	case "restore":
		return 0, a.restore(s, req.file)
	case "passwd":
		return 0, a.changePassword(s, req.provider, req.name)
	case "":
		req.provider, err = a.choose(providers, "aisg", "")
		if err != nil {
			return 1, err
		}
		req.command, req.pick = "launch", true
	}

	data, err := s.readIndex()
	if err != nil {
		return 1, err
	}
	if req.command == "list" {
		return 0, a.list(data, req.json)
	}
	names := data.Profiles[req.provider]
	const create = "+ Add account"
	if interactiveLaunch {
		names = append(slices.Clone(names), create)
	}
	if len(names) == 0 {
		return 1, fmt.Errorf("no %s profiles; start with: aisg add %s personal", req.provider, req.provider)
	}
	if req.name == "" {
		req.name = data.Defaults[req.provider]
		if req.pick {
			req.name, err = a.choose(names, "Choose "+req.provider+" account", req.name)
			if err != nil {
				return 1, err
			}
		}
	}
	if interactiveLaunch && req.name == create {
		return a.addFromPicker(req.provider)
	}
	if !slices.Contains(names, req.name) {
		return 1, fmt.Errorf("unknown %s profile %q; see 'aisg list'", req.provider, req.name)
	}
	if req.command == "switch" {
		err := s.updateIndex(func(data *index) error {
			if !slices.Contains(data.Profiles[req.provider], req.name) {
				return errors.New("profile is missing from the index")
			}
			data.Defaults[req.provider] = req.name
			return nil
		})
		if err != nil {
			return 1, err
		}
		fmt.Fprintf(a.out, "Selected %s/%s. Launch with: aisg %s\n", req.provider, req.name, req.provider)
		return 0, nil
	}
	return a.credentials(s, req.action)
}

func (a app) list(data index, asJSON bool) error {
	if asJSON {
		encoder := json.NewEncoder(a.out)
		encoder.SetIndent("", "  ")
		return encoder.Encode(data)
	}
	count := 0
	for _, provider := range providers {
		for _, name := range data.Profiles[provider] {
			marker := " "
			if name == data.Defaults[provider] {
				marker = "*"
			}
			fmt.Fprintf(a.out, "%s %-8s %s\n", marker, provider, name)
			count++
		}
	}
	if count == 0 {
		fmt.Fprintln(a.out, "No accounts yet. Run: aisg add PROVIDER NAME")
	} else {
		fmt.Fprintln(a.out, "\n* default profile; login validity is checked by the provider when launched")
	}
	return nil
}

func main() {
	unix.Umask(0077)
	a := app{os.Stdin, os.Stdout, os.Stderr, bufio.NewReader(os.Stdin)}
	req, err := parse(os.Args[1:])
	code := 2
	if err == nil {
		code, err = a.run(req)
	}
	if err != nil {
		fmt.Fprintln(a.err, "aisg:", err)
		if errors.Is(err, cancelled) || errors.Is(err, io.EOF) {
			code = 130
		} else if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}
