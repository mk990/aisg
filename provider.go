package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode"

	"golang.org/x/sys/unix"
)

var isolatedEnv = []string{
	"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL",
	"ANTHROPIC_PROFILE", "ANTHROPIC_CUSTOM_HEADERS",
	"CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_OAUTH_REFRESH_TOKEN",
	"CLAUDE_CODE_OAUTH_SCOPES", "CLAUDE_CODE_API_KEY_HELPER",
	"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX",
	"CLAUDE_CODE_USE_FOUNDRY", "CLAUDE_CODE_SIMPLE",
	"OPENAI_API_KEY", "CODEX_API_KEY", "OPENAI_BASE_URL",
	"CODEX_ACCESS_TOKEN", "CODEX_AUTH_TOKEN", "OPENAI_ORG_ID",
	"OPENAI_ORGANIZATION", "OPENAI_PROJECT_ID",
	"CODEX_HOME", "CLAUDE_CONFIG_DIR", "CLAUDE_SECURESTORAGE_CONFIG_DIR",
	"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT",
}

var additionalProviderEnv = []string{
	"XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_CONFIG_HOME",
	"OPENCODE_DB", "OPENCODE_CONFIG", "OPENCODE_CONFIG_DIR", "OPENCODE_CONFIG_CONTENT", "OPENCODE_SERVER",
	"OPENCODE_API_KEY", "OPENCODE_ZEN_API_KEY", "OPENCODE_GO_API_KEY",
	"HOME", "AGY_HOME", "AGY_CLI_FORCE_FILE_TOKEN_STORAGE", "AGY_ADC_AUTH",
	"GEMINI_API_KEY", "GOOGLE_API_KEY", "GOOGLE_APPLICATION_CREDENTIALS",
	"GOOGLE_CLOUD_PROJECT", "GOOGLE_CLOUD_QUOTA_PROJECT", "GOOGLE_CLOUD_LOCATION",
}

const agyCredentialFile = ".gemini/antigravity-cli/antigravity-oauth-token"

var codexOptions = []string{"-c", `cli_auth_credentials_store="file"`, "-c", `forced_login_method="chatgpt"`}

func providerEnv(provider, dir, token string) []string {
	var env []string
	extended := provider == "opencode" || provider == "agy"
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if !slices.Contains(isolatedEnv, name) && (!extended || !slices.Contains(additionalProviderEnv, name)) {
			env = append(env, entry)
		}
	}
	if extended {
		home := filepath.Join(dir, "home")
		env = append(env, "HOME="+home,
			"XDG_DATA_HOME="+filepath.Join(home, ".local", "share"),
			"XDG_STATE_HOME="+filepath.Join(home, ".local", "state"),
			"XDG_CACHE_HOME="+filepath.Join(home, ".cache"),
			"XDG_CONFIG_HOME="+filepath.Join(home, ".config"),
		)
		if provider == "agy" {
			return append(env, "AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1")
		}
		return append(env, "OPENCODE_DB="+filepath.Join(dir, openCodeDatabaseDir, openCodeDatabase))
	}
	if provider == "codex" {
		return append(env, "CODEX_HOME="+dir)
	}
	env = append(env, "CLAUDE_CONFIG_DIR="+dir)
	if token != "" {
		env = append(env, "CLAUDE_CODE_OAUTH_TOKEN="+token)
	}
	return env
}

func validToken(token string) bool {
	return strings.HasPrefix(token, "sk-ant-oat") && !strings.ContainsFunc(token, unicode.IsSpace)
}

func validAuth(data []byte) bool {
	data = bytes.TrimSpace(data)
	return len(data) != 0 && data[0] == '{' && json.Valid(data)
}

type action struct {
	command, provider, name string
	paste, device           bool
	args                    []string
}

func (a app) credentials(s store, op action) (int, error) {
	dir, guard, err := s.lockProfile(op.provider, op.name, true)
	if err != nil {
		return 1, err
	}
	defer guard.Close()
	if op.provider == "opencode" {
		return a.openCode(op, dir, guard)
	}
	if op.provider == "claude" && op.command == "launch" && slices.Contains(op.args, "--bare") {
		return 1, errors.New("Claude --bare does not support subscription tokens")
	}

	path, vaultPath := credentialPaths(dir, op.provider)
	if op.provider == "agy" {
		if err := privateDir(filepath.Dir(path)); err != nil {
			return 1, err
		}
	}
	raw, err := readFile(vaultPath, true)
	if err != nil {
		return 1, err
	}
	plain, err := readFile(path, true)
	defer clear(plain)
	if err != nil {
		return 1, err
	}
	if raw == nil && plain == nil && op.command != "login" {
		return 1, fmt.Errorf("profile needs login: aisg login %s %s", op.provider, op.name)
	}

	var executable string
	if op.command == "launch" || (op.command == "login" && !op.paste) {
		executable, err = exec.LookPath(op.provider)
		if err != nil {
			return 1, fmt.Errorf("%s is not installed or not on PATH; run 'aisg doctor'", op.provider)
		}
	}

	profile := op.provider + "/" + op.name
	v, saved, err := a.openVault(vaultPath, profile, raw)
	defer clear(saved)
	if err != nil {
		return 1, err
	}
	nativeClaude := op.provider == "claude" && validClaudeAuth(saved)
	validate := validAuth
	if op.provider == "agy" {
		validate = validAgyAuth
	}
	if nativeClaude {
		path = filepath.Join(dir, claudeAuthFile)
		plain, err = readFile(path, true)
		defer clear(plain)
		if err != nil {
			return 1, err
		}
		validate = validClaudeAuth
	} else if op.provider == "claude" {
		validate = func(data []byte) bool {
			return validToken(string(bytes.TrimSpace(data)))
		}
	}
	if plain != nil {
		if raw == nil || op.provider != "claude" || nativeClaude {
			if validate(plain) {
				if !bytes.Equal(plain, saved) {
					if err := v.save(plain); err != nil {
						return 1, err
					}
				}
				saved = plain
			} else if raw == nil {
				if op.command != "login" {
					return 1, fmt.Errorf("invalid saved credentials; run: aisg login %s %s", op.provider, op.name)
				}
			} else {
				fmt.Fprintf(a.err, "Ignoring an incomplete %s and keeping the encrypted credentials.\n", filepath.Base(path))
			}
		}
		if err := removeCredential(path); err != nil {
			return 1, err
		}
	}

	if op.command == "encrypt" {
		fmt.Fprintf(a.out, "Encrypted credentials for %s.\n", profile)
		return 0, nil
	}
	if op.command == "launch" && len(saved) == 0 {
		return 1, fmt.Errorf("profile needs login: aisg login %s %s", op.provider, op.name)
	}
	if op.provider == "claude" {
		if nativeClaude && op.command == "launch" {
			return a.runManaged(op, executable, op.args, dir, path, guard, v, saved, validate)
		}
		return a.claude(op, executable, dir, guard, v, saved)
	}

	// Establish the password before the provider can write new credentials.
	if raw == nil && len(saved) == 0 {
		if err := v.save(nil); err != nil {
			return 1, err
		}
	}
	if op.provider == "agy" {
		if op.command == "login" {
			fmt.Fprintln(a.err, "Complete Google sign-in in Antigravity CLI, then exit to save the profile.")
		}
		return a.runManaged(op, executable, op.args, dir, path, guard, v, saved, validate)
	}
	args := slices.Clone(codexOptions)
	if op.command == "login" {
		args = append(args, "login")
		if op.device {
			args = append(args, "--device-auth")
		}
	} else {
		args = append(args, op.args...)
	}
	return a.runManaged(op, executable, args, dir, path, guard, v, saved, validate)
}

func validAgyAuth(data []byte) bool {
	return len(bytes.TrimSpace(data)) != 0
}

func (a app) claude(op action, executable, dir string, guard *os.File, v vault, saved []byte) (int, error) {
	if op.command == "launch" {
		token := strings.TrimSpace(string(saved))
		if !validToken(token) {
			return 1, fmt.Errorf("invalid saved token; run: aisg login claude %s", op.name)
		}
		fmt.Fprintf(a.err, "→ claude/%s\n", op.name)
		// Keep the profile locked after exec replaces the wrapper.
		if _, err := unix.FcntlInt(guard.Fd(), unix.F_SETFD, 0); err != nil {
			return 1, err
		}
		return 1, unix.Exec(executable, append([]string{executable}, op.args...), providerEnv("claude", dir, token))
	}

	if !op.paste {
		fmt.Fprintln(a.err, "Sign in to the intended Claude account, then copy the generated token.")
		signals, stop := providerSignals()
		code, err := a.runProvider(executable, []string{"setup-token"}, providerEnv("claude", dir, ""), guard, signals)
		stop()
		if err != nil || code != 0 {
			return code, err
		}
	}
	token, err := password(a.in, a.err, "Paste subscription token (hidden): ")
	defer clear(token)
	if err != nil {
		return 1, err
	}
	tokenValue := bytes.TrimSpace(token)
	if !validToken(string(tokenValue)) {
		return 1, errors.New("expected a Claude subscription token from 'claude setup-token'; nothing saved")
	}
	if err := v.save(tokenValue); err != nil {
		return 1, err
	}
	fmt.Fprintf(a.out, "Saved encrypted token for claude/%s.\n", op.name)
	return 0, nil
}

func (a app) runManaged(op action, executable string, args []string, dir, path string, guard *os.File, v vault, saved []byte, validate func([]byte) bool) (int, error) {
	signals, stop := providerSignals()
	defer stop()
	if len(saved) != 0 {
		if !validate(saved) {
			return 1, fmt.Errorf("invalid saved credentials; run: aisg login %s %s", op.provider, op.name)
		}
		// The vault is already durable. Write directly so a crash cannot leave
		// a second plaintext copy under a temporary file name.
		f, err := openFile(path, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL)
		if err != nil {
			return 1, err
		}
		_, writeErr := f.Write(saved)
		if err := errors.Join(writeErr, f.Close()); err != nil {
			return 1, errors.Join(err, removeCredential(path))
		}
	}

	if op.command == "launch" {
		fmt.Fprintf(a.err, "→ %s/%s\n", op.provider, op.name)
	}
	code, runErr := a.runProvider(executable, args, providerEnv(op.provider, dir, ""), guard, signals)
	if err := finishManaged(path, v, saved, code == 0 && runErr == nil, validate); err != nil {
		return 1, errors.Join(runErr, err)
	}
	return code, runErr
}

func finishManaged(path string, v vault, saved []byte, success bool, validate func([]byte) bool) error {
	current, err := readFile(path, true)
	defer clear(current)
	if err != nil {
		return err
	}
	if current == nil {
		// A successful logout removes the credential file. Keep the password but clear
		// the login so the next launch cannot restore logged-out credentials.
		if len(saved) != 0 && success {
			return v.save(nil)
		}
		return nil
	}
	if !validate(current) {
		return errors.Join(fmt.Errorf("provider wrote an invalid %s; existing encrypted credentials were preserved", filepath.Base(path)), removeCredential(path))
	}
	if !bytes.Equal(current, saved) {
		if err := v.save(current); err != nil {
			return fmt.Errorf("could not save encrypted credentials; %s was retained for recovery: %w", filepath.Base(path), err)
		}
	}
	return removeCredential(path)
}

func providerSignals() (<-chan os.Signal, func()) {
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	return signals, func() { signal.Stop(signals) }
}

func (a app) runProvider(executable string, args, env []string, guard *os.File, signals <-chan os.Signal) (int, error) {
	cmd := exec.Command(executable, args...)
	cmd.Env = env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = a.in, a.out, a.err
	if guard != nil {
		// The provider holds the same lock if the wrapper dies first.
		cmd.ExtraFiles = []*os.File{guard}
	}
	if err := cmd.Start(); err != nil {
		return 1, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	for {
		select {
		case received := <-signals:
			_ = cmd.Process.Signal(received)
		case err := <-done:
			if err == nil {
				return 0, nil
			}
			var status *exec.ExitError
			if errors.As(err, &status) {
				if ws, ok := status.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
					return 128 + int(ws.Signal()), nil
				}
				return status.ExitCode(), nil
			}
			return 1, err
		}
	}
}
