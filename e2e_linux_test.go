package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const oldAuth = `{"tokens":{"access_token":"fake-codex-original"}}`
const newAuth = `{"tokens":{"access_token":"fake-codex-refreshed"}}`
const fakeToken = "sk-ant-oat-fake-claude"
const originalClaude = `{"claudeAiOauth":{"accessToken":"sk-ant-oat-device-original","refreshToken":"device-refresh-original"}}`
const refreshedClaude = `{"claudeAiOauth":{"accessToken":"sk-ant-oat-device-updated","refreshToken":"device-refresh-updated"}}`
const secret = "test profile password"

func TestMain(m *testing.M) {
	switch filepath.Base(os.Args[0]) {
	case "aisg":
		main()
	case "claude", "codex":
		os.Exit(fakeProvider(filepath.Base(os.Args[0]), os.Args[1:]))
	case "opencode":
		os.Exit(fakeOpenCode(os.Args[1:]))
	case "agy":
		os.Exit(fakeAgy(os.Args[1:]))
	}
	os.Exit(m.Run())
}

const openCodeFixture = `[{"provider":"openai","key":"test-opencode-db-secret"}]`
const agyFixture = `{"token":{"access_token":"test-agy-private-token"}}`

func fakeOpenCode(args []string) int {
	if slices.Equal(args, []string{"auth", "export", "--standalone"}) {
		fmt.Println(openCodeFixture)
		return 0
	}
	path := os.Getenv("OPENCODE_DB")
	configuration, err := os.ReadFile(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "opencode", "service.json"))
	if path == "" || err != nil || !bytes.Contains(configuration, []byte(`"disabled":true`)) ||
		os.Getenv("OPENCODE_API_KEY") != "" {
		return 85
	}
	switch {
	case slices.Equal(args, []string{"auth", "import", "--standalone"}):
		imported, err := io.ReadAll(os.Stdin)
		if err != nil || string(imported) != openCodeFixture {
			return 86
		}
		fallthrough
	case slices.Equal(args, []string{"auth", "login", "--standalone"}):
		if err := os.WriteFile(path, []byte(openCodeFixture), 0600); err != nil {
			return 87
		}
		if err := os.WriteFile(path+"-wal", []byte("test OpenCode WAL"), 0600); err != nil {
			return 88
		}
	case slices.Equal(args, []string{"auth", "list"}):
		data, err := os.ReadFile(path)
		wal, walErr := os.ReadFile(path + "-wal")
		if err != nil || string(data) != openCodeFixture || walErr != nil || string(wal) != "test OpenCode WAL" {
			return 89
		}
	default:
		return 90
	}
	return 0
}

func fakeAgy(args []string) int {
	path := filepath.Join(os.Getenv("HOME"), agyCredentialFile)
	if os.Getenv("AGY_CLI_FORCE_FILE_TOKEN_STORAGE") != "1" || os.Getenv("GEMINI_API_KEY") != "" {
		return 84
	}
	if len(args) == 0 {
		if err := os.WriteFile(path, []byte(agyFixture), 0600); err == nil {
			return 0
		}
	}
	if slices.Equal(args, []string{"verify"}) {
		data, err := os.ReadFile(path)
		if err == nil && string(data) == agyFixture {
			return 0
		}
	}
	return 83
}

func fakeProvider(provider string, args []string) int {
	if os.Getenv("OPENAI_API_KEY") != "" || os.Getenv("ANTHROPIC_API_KEY") != "" {
		return 90
	}
	if provider == "claude" {
		if slices.Equal(args, []string{"setup-token"}) {
			return 0
		}
		if filepath.Base(os.Getenv("CLAUDE_CONFIG_DIR")) == "device" {
			path := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), claudeAuthFile)
			data, err := os.ReadFile(path)
			if err != nil || os.Getenv("CLAUDE_CODE_OAUTH_TOKEN") != "" ||
				os.Getenv("CLAUDE_SECURESTORAGE_CONFIG_DIR") != "" {
				return 91
			}
			switch {
			case slices.Equal(args, []string{"refresh-import"}) && string(data) == originalClaude:
				if err := os.WriteFile(path, []byte(refreshedClaude), 0600); err == nil {
					return 0
				}
			case slices.Equal(args, []string{"verify-import"}) && string(data) == refreshedClaude:
				return 0
			}
			return 91
		}
		if os.Getenv("CLAUDE_CODE_OAUTH_TOKEN") != fakeToken ||
			filepath.Base(os.Getenv("CLAUDE_CONFIG_DIR")) != "personal" ||
			!slices.Equal(args, []string{"--help", "two words"}) {
			return 91
		}
		fmt.Println("Claude arguments and credentials verified")
		return 17
	}
	home := os.Getenv("CODEX_HOME")
	if os.Getenv("CLAUDE_CODE_OAUTH_TOKEN") != "" || filepath.Base(home) != "work" ||
		len(args) < len(codexOptions) || !slices.Equal(args[:len(codexOptions)], codexOptions) {
		return 92
	}
	args = args[len(codexOptions):]
	auth := filepath.Join(home, "auth.json")
	switch {
	case slices.Equal(args, []string{"login", "--device-auth"}):
		if err := os.WriteFile(auth, []byte(oldAuth), 0666); err != nil {
			return 93
		}
	case slices.Equal(args, []string{"exec", "test prompt"}):
		b, err := os.ReadFile(auth)
		if err != nil || string(b) != oldAuth {
			return 94
		}
		if err := os.WriteFile(auth, []byte(newAuth), 0600); err != nil {
			return 95
		}
		return 23
	case slices.Equal(args, []string{"verify-refresh"}):
		b, err := os.ReadFile(auth)
		if err != nil || string(b) != newAuth {
			return 96
		}
	case slices.Equal(args, []string{"logout"}):
		if err := os.Remove(auth); err != nil {
			return 97
		}
	case slices.Equal(args, []string{"interrupt"}):
		signal.Ignore(syscall.SIGHUP)
		if err := os.WriteFile(auth, []byte(newAuth), 0600); err != nil {
			return 98
		}
		fmt.Println("Refreshed auth is live")
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
			if _, err := os.Stat(filepath.Join(home, "release-test-provider")); err == nil {
				return 0
			}
			time.Sleep(10 * time.Millisecond)
		}
		return 99
	default:
		return 99
	}
	return 0
}

type terminalRun struct {
	t      *testing.T
	master *os.File
	cmd    *exec.Cmd
	chunks <-chan string
	output strings.Builder
}

func startTerminal(t *testing.T, binary string, args ...string) *terminalRun {
	t.Helper()
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	master := os.NewFile(uintptr(fd), "/dev/ptmx")
	t.Cleanup(func() { master.Close() })
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	number, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	slave, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer slave.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &unix.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		if cmd.ProcessState == nil {
			_ = cmd.Wait()
		}
	})
	chunks := make(chan string, 16)
	go func() {
		defer close(chunks)
		buf := make([]byte, 4096)
		for {
			n, err := master.Read(buf)
			if n != 0 {
				select {
				case chunks <- string(buf[:n]):
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return &terminalRun{t: t, master: master, cmd: cmd, chunks: chunks}
}

func (r *terminalRun) expect(prompt string) {
	r.t.Helper()
	for !strings.Contains(r.output.String(), prompt) {
		select {
		case chunk, ok := <-r.chunks:
			if !ok {
				r.t.Fatalf("expected %q, got %q", prompt, r.output.String())
			}
			r.output.WriteString(chunk)
		case <-time.After(4 * time.Second):
			r.t.Fatalf("timed out waiting for %q, got %q", prompt, r.output.String())
		}
	}
}

func (r *terminalRun) reply(prompt, input string) {
	r.t.Helper()
	r.expect(prompt)
	if _, err := io.WriteString(r.master, input+"\r"); err != nil {
		r.t.Fatal(err)
	}
}

func (r *terminalRun) finish(code int) string {
	r.t.Helper()
	for chunk := range r.chunks {
		r.output.WriteString(chunk)
	}
	err := r.cmd.Wait()
	if actual := r.cmd.ProcessState.ExitCode(); actual != code {
		r.t.Fatalf("exit %d, want %d (%v): %q", actual, code, err, r.output.String())
	}
	output := r.output.String()
	for _, credential := range []string{secret, fakeToken, "fake-codex-original", "fake-codex-refreshed", "sk-ant-oat-device-", "device-refresh-", "test-opencode-db-secret", "test-agy-private-token", nextPassword, backupPassword} {
		if strings.Contains(output, credential) {
			r.t.Fatal("terminal exposed a test credential")
		}
	}
	return output
}

func testBinaries(t *testing.T, root string) string {
	t.Helper()
	bin := t.TempDir()
	t.Setenv("AIS_HOME", root)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("OPENAI_API_KEY", "inherited-test-value")
	t.Setenv("ANTHROPIC_API_KEY", "inherited-test-value")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range append([]string{"aisg"}, providers...) {
		if err := os.Symlink(exe, filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(bin, "aisg")
}

func TestProvidersEndToEnd(t *testing.T) {
	root := t.TempDir()
	aisg := testBinaries(t, root)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "inherited-test-value")
	run := func(args ...string) *terminalRun { return startTerminal(t, aisg, args...) }
	unlock := func(r *terminalRun, provider string) {
		r.reply("Password for "+provider+": ", secret)
	}
	create := func(r *terminalRun, profile string) {
		r.reply("Create password for "+profile+": ", secret)
		r.reply("Confirm password: ", secret)
	}
	checkVault := func(provider, name, plaintext, marker string) []byte {
		t.Helper()
		path := filepath.Join(root, provider, name, plaintext)
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("plaintext path remains after exit: %v", err)
		}
		raw, err := os.ReadFile(path + ".enc")
		if err != nil || !bytes.HasPrefix(raw, []byte(vaultMagic)) || bytes.Contains(raw, []byte(marker)) {
			t.Fatalf("expected an encrypted credential: %v", err)
		}
		info, err := os.Stat(path + ".enc")
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("expected mode 0600: %v", err)
		}
		return raw
	}

	c := run("add", "claude", "personal")
	create(c, "claude/personal")
	c.reply("Paste subscription token (hidden): ", fakeToken)
	c.finish(0)
	before := checkVault("claude", "personal", "token", fakeToken)
	c = run("claude", "--", "--help", "two words")
	c.reply("Password for claude/personal: ", "wrong password")
	if !strings.Contains(c.finish(1), "incorrect password") {
		t.Fatal("wrong password was not rejected")
	}
	c = run("login", "claude", "personal", "--paste")
	unlock(c, "claude/personal")
	c.reply("Paste subscription token (hidden): ", "invalid")
	c.finish(1)
	if !bytes.Equal(before, checkVault("claude", "personal", "token", fakeToken)) {
		t.Fatal("failed login replaced the encrypted Claude token")
	}
	c = run("claude", "--", "--help", "two words")
	unlock(c, "claude/personal")
	c.finish(17)

	run("add", "codex", "personal", "--no-login").finish(0)
	c = run("add", "codex", "work", "--device")
	create(c, "codex/work")
	c.finish(0)
	codexBefore := checkVault("codex", "work", "auth.json", "fake-codex-original")
	if output := run("codex", "missing").finish(1); !strings.Contains(output, `unknown codex profile "missing"`) || strings.Contains(output, "Password for ") {
		t.Fatalf("expected an unknown profile error before unlocking: %q", output)
	}
	c = run("codex", "work", "--", "exec", "test prompt")
	unlock(c, "codex/work")
	c.finish(23)
	if bytes.Equal(codexBefore, checkVault("codex", "work", "auth.json", "fake-codex-refreshed")) {
		t.Fatal("Codex refresh did not update the vault")
	}
	if !strings.Contains(run("list", "--json").finish(0), `"codex": "personal"`) {
		t.Fatal("one-off launch changed the default Codex profile")
	}
	run("switch", "codex", "work").finish(0)
	c = run("codex", "--", "verify-refresh")
	unlock(c, "codex/work")
	c.finish(0)
	c = run("codex", "--", "logout")
	unlock(c, "codex/work")
	c.finish(0)
	c = run("codex")
	unlock(c, "codex/work")
	if !strings.Contains(c.finish(1), "profile needs login") {
		t.Fatal("Codex logout was not persisted")
	}

	c = run("login", "codex", "work", "--device-code")
	unlock(c, "codex/work")
	c.finish(0)
	c = run("codex", "--", "interrupt")
	unlock(c, "codex/work")
	c.expect("Refreshed auth is live")
	if !strings.Contains(run("remove", "codex", "work", "--yes").finish(1), "profile is already in use") {
		t.Fatal("remove accepted a running profile")
	}
	if !strings.Contains(run("status").finish(0), "in use") {
		t.Fatal("status omitted the running profile")
	}
	if err := c.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(run("encrypt", "codex", "work").finish(1), "profile is already in use") {
		t.Fatal("profile lock was released while the provider was still active")
	}
	dir := filepath.Join(root, "codex", "work")
	if err := os.WriteFile(filepath.Join(dir, "release-test-provider"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	c.finish(-1)
	c = run("encrypt", "codex", "work")
	unlock(c, "codex/work")
	c.finish(0)
	c = run("codex", "--", "verify-refresh")
	unlock(c, "codex/work")
	c.finish(0)
	checkVault("codex", "work", "auth.json", "fake-codex-refreshed")

	run("add", "claude", "legacy", "--no-login").finish(0)
	legacy := filepath.Join(root, "claude", "legacy", "token")
	if err := os.WriteFile(legacy, []byte(fakeToken+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c = run("encrypt", "claude", "legacy")
	create(c, "claude/legacy")
	c.finish(0)
	raw := checkVault("claude", "legacy", "token", fakeToken)
	raw[len(raw)-1] ^= 1
	if err := os.WriteFile(legacy+".enc", raw, 0600); err != nil {
		t.Fatal(err)
	}
	c = run("claude", "--profile", "legacy")
	unlock(c, "claude/legacy")
	if !strings.Contains(c.finish(1), "damaged credential vault") {
		t.Fatal("tampered ciphertext was accepted")
	}
}

func TestImportCurrentAccountEndToEnd(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	aisg := testBinaries(t, root)
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	claudeSource := filepath.Join(home, "custom-claude")
	t.Setenv("CLAUDE_SECURESTORAGE_CONFIG_DIR", claudeSource)
	for _, dir := range []string{claudeSource, filepath.Join(home, ".codex")} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	claudePath := filepath.Join(claudeSource, claudeAuthFile)
	codexPath := filepath.Join(home, ".codex", "auth.json")
	fullClaude := strings.TrimSuffix(originalClaude, "}") + `,"mcpOAuth":{"server":"unrelated-secret"}}`
	writeSource := func(path, fixture string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(fixture), 0640); err != nil {
			t.Fatal(err)
		}
	}
	writeSource(claudePath, fullClaude)
	writeSource(codexPath, `{"auth_mode":"apikey","OPENAI_API_KEY":"unrelated"}`)
	run := func(args ...string) *terminalRun { return startTerminal(t, aisg, args...) }
	if !strings.Contains(run("import", "codex", "rejected").finish(1), "does not contain a ChatGPT subscription login") {
		t.Fatal("an API key was accepted as a subscription")
	}
	writeSource(codexPath, oldAuth)
	c := run("import", "codex", "cancelled")
	c.reply("Create password for codex/cancelled: ", secret)
	c.reply("Confirm password: ", "mismatched")
	c.finish(1)
	if output := run("list", "--json").finish(0); strings.Contains(output, "rejected") || strings.Contains(output, "cancelled") {
		t.Fatal("failed imports registered profiles")
	}
	checkEncrypted := func(dir, file string) {
		t.Helper()
		path := filepath.Join(root, dir, file)
		data, err := os.ReadFile(path + ".enc")
		if err != nil || !bytes.HasPrefix(data, []byte(vaultMagic)) ||
			bytes.Contains(data, []byte("device-refresh-")) || bytes.Contains(data, []byte("fake-codex-")) {
			t.Fatalf("expected encrypted account data: %v", err)
		}
	}
	for _, entry := range []struct{ provider, name, vault, live string }{
		{"claude", "device", "token", claudeAuthFile},
		{"codex", "work", "auth.json", "auth.json"},
	} {
		profile := entry.provider + "/" + entry.name
		c = run("import", entry.provider, entry.name)
		c.reply("Create password for "+profile+": ", secret)
		c.reply("Confirm password: ", secret)
		c.finish(0)
		if !strings.Contains(run("import", entry.provider, entry.name).finish(1), "already has credentials") {
			t.Fatal("import would overwrite an existing profile")
		}
		checkEncrypted(profile, entry.vault)
		switch entry.provider {
		case "claude":
			c = run("claude", "--", "refresh-import")
			c.reply("Password for "+profile+": ", secret)
			c.finish(0)
			c = run("claude", "--", "verify-import")
		case "codex":
			c = run("codex", "--", "exec", "test prompt")
			c.reply("Password for "+profile+": ", secret)
			c.finish(23)
			c = run("codex", "--", "verify-refresh")
		}
		c.reply("Password for "+profile+": ", secret)
		c.finish(0)
		checkEncrypted(profile, entry.vault)
		if _, err := os.Lstat(filepath.Join(root, profile, entry.live)); !os.IsNotExist(err) {
			t.Fatalf("live credentials remained after the session: %v", err)
		}
	}
	for path, want := range map[string]string{claudePath: fullClaude, codexPath: oldAuth} {
		data, err := os.ReadFile(path)
		info, statErr := os.Stat(path)
		if err != nil || string(data) != want || statErr != nil || info.Mode().Perm() != 0640 {
			t.Fatal("import changed the source credential file or its permissions")
		}
	}

	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", fakeToken)
	run("add", "claude", "personal", "--no-login").finish(0)
	c = run("import", "claude", "personal")
	c.reply("Create password for claude/personal: ", secret)
	c.reply("Confirm password: ", secret)
	c.finish(0)
	c = run("claude", "--profile", "personal", "--", "--help", "two words")
	c.reply("Password for claude/personal: ", secret)
	c.finish(17)
}

func TestAdditionalProvidersAndRemoval(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	aisg := testBinaries(t, root)
	t.Setenv("HOME", home)
	t.Setenv("OPENCODE_API_KEY", "inherited-test-value")
	t.Setenv("GEMINI_API_KEY", "inherited-test-value")
	if err := os.WriteFile(filepath.Join(root, "profiles.json"),
		[]byte(`{"version":1,"profiles":{"claude":["legacy"],"codex":[]},"defaults":{"claude":"legacy"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(home, agyCredentialFile)
	if err := os.MkdirAll(filepath.Dir(source), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte(agyFixture), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) *terminalRun { return startTerminal(t, aisg, args...) }
	checkVault := func(provider, name, liveName, vaultName, marker string) {
		t.Helper()
		dir := filepath.Join(root, provider, name)
		if _, err := os.Lstat(filepath.Join(dir, liveName)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("plaintext remained after provider exit: %v", err)
		}
		raw, err := os.ReadFile(filepath.Join(dir, vaultName))
		if err != nil || !bytes.HasPrefix(raw, []byte(vaultMagic)) || bytes.Contains(raw, []byte(marker)) {
			t.Fatalf("expected encrypted provider credentials: %v", err)
		}
	}
	for _, cfg := range []struct {
		provider             string
		launch               []string
		live, sealed, marker string
	}{
		{"opencode", []string{"auth", "list"}, "database", "opencode.db.enc", "test-opencode-db-secret"},
		{"agy", []string{"verify"}, filepath.Join("home", agyCredentialFile), "antigravity-oauth-token.enc", "test-agy-private-token"},
	} {
		for _, action := range []string{"add", "import"} {
			c := run(action, cfg.provider, action)
			c.reply("Create password for "+cfg.provider+"/"+action+": ", secret)
			c.reply("Confirm password: ", secret)
			c.finish(0)
			args := append([]string{cfg.provider, "--profile", action, "--"}, cfg.launch...)
			c = run(args...)
			c.reply("Password for "+cfg.provider+"/"+action+": ", secret)
			c.finish(0)
			checkVault(cfg.provider, action, cfg.live, cfg.sealed, cfg.marker)
		}
		run("remove", cfg.provider, "add", "--yes").finish(0)
		if _, err := os.Lstat(filepath.Join(root, cfg.provider, "add")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("removed profile directory still exists: %v", err)
		}
		data := run("list", "--json").finish(0)
		if !strings.Contains(data, `"`+cfg.provider+`": "import"`) || !strings.Contains(data, `"claude": "legacy"`) {
			t.Fatal("removing a default did not select the next profile independently")
		}

		// Simulate an interruption after moving the directory but before the
		// updated profile index was committed.
		dir := filepath.Join(root, cfg.provider, "import")
		if err := os.Rename(dir, removalPath(dir)); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(run(cfg.provider).finish(1), "profile removal is pending") {
			t.Fatal("a pending removal did not block launch")
		}
		run("remove", cfg.provider, "import", "--yes").finish(0)
		data = run("list", "--json").finish(0)
		if strings.Contains(data, `"`+cfg.provider+`": "import"`) {
			t.Fatal("the last profile is still listed as default")
		}
		if _, err := os.Lstat(removalPath(dir)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("profile removal did not clean up the staged directory: %v", err)
		}
		run("add", cfg.provider, "import", "--no-login").finish(0)
		if _, err := os.Lstat(filepath.Join(dir, cfg.sealed)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("recreated profile inherited removed credentials: %v", err)
		}
	}
}

const nextPassword = "replacement local passphrase"
const backupPassword = "separate archive passphrase"

func TestProfileMaintenanceEndToEnd(t *testing.T) {
	root := t.TempDir()
	aisg := testBinaries(t, root)
	run := func(args ...string) *terminalRun { return startTerminal(t, aisg, args...) }

	c := run("add", "claude", "personal", "--paste")
	c.reply("Create password for claude/personal: ", secret)
	c.reply("Confirm password: ", secret)
	c.reply("Paste subscription token (hidden): ", fakeToken)
	c.finish(0)
	run("add", "codex", "work", "--no-login").finish(0)
	if output := run("status", "--json").finish(0); !strings.Contains(output, `"status": "saved"`) ||
		!strings.Contains(output, `"status": "needs login"`) {
		t.Fatal("status did not recognize both saved and empty profiles")
	}

	c = run("passwd", "claude", "personal")
	c.reply("Password for claude/personal: ", secret)
	c.reply("Create password for claude/personal: ", nextPassword)
	c.reply("Confirm password: ", "mismatched")
	c.finish(1)
	c = run("claude", "--", "--help", "two words")
	c.reply("Password for claude/personal: ", secret)
	c.finish(17)

	c = run("passwd", "claude", "personal")
	c.reply("Password for claude/personal: ", secret)
	c.reply("Create password for claude/personal: ", nextPassword)
	c.reply("Confirm password: ", nextPassword)
	c.finish(0)
	c = run("claude", "--", "--help", "two words")
	c.reply("Password for claude/personal: ", secret)
	if !strings.Contains(c.finish(1), "incorrect password") {
		t.Fatal("old profile password was accepted after rotation")
	}

	live := filepath.Join(root, "codex", "work", "auth.json")
	if err := os.WriteFile(live, []byte(oldAuth), 0600); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(run("status").finish(0), "recovery needed") {
		t.Fatal("status did not detect pending plaintext credentials")
	}
	backup := filepath.Join(t.TempDir(), "profiles.backup")
	if !strings.Contains(run("backup", backup).finish(1), "needs recovery") {
		t.Fatal("backup silently skipped pending credentials")
	}
	if err := os.Remove(live); err != nil {
		t.Fatal(err)
	}
	c = run("backup", backup)
	c.reply("Create password for backup: ", backupPassword)
	c.reply("Confirm password: ", backupPassword)
	c.finish(0)
	data, err := os.ReadFile(backup)
	if err != nil || !hasVaultHeader(data) || bytes.Contains(data, []byte("personal")) || bytes.Contains(data, []byte(fakeToken)) {
		t.Fatalf("expected backup data and profile names to be encrypted: %v", err)
	}
	info, err := os.Stat(backup)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("backup file should have mode 0600: %v", err)
	}
	run("backup", backup).finish(1)

	destination := t.TempDir()
	t.Setenv("AIS_HOME", destination)
	run("add", "codex", "other", "--no-login").finish(0)
	c = run("restore", backup)
	c.reply("Password for backup: ", "wrong backup password")
	c.finish(1)
	if strings.Contains(run("list", "--json").finish(0), "personal") {
		t.Fatal("wrong password restored a profile")
	}

	// Simulate an interruption after the encrypted directory has been
	// restored but before its entry has been committed to the index.
	snapshot, err := (store{root}).backupProfiles()
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(payload)
	pending := restoredProfile{
		dir: filepath.Join(destination, "claude", "personal"), provider: "claude",
		marker: []byte(hex.EncodeToString(digest[:]) + " claude/personal\n"),
		vault:  snapshot.Vaults["claude/personal"],
	}
	if err := pending.stage(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(run("add", "claude", "personal", "--no-login").finish(1), "restore is pending") {
		t.Fatal("a new profile could adopt the staged credentials")
	}
	c = run("restore", backup)
	c.reply("Password for backup: ", backupPassword)
	c.finish(0)
	if output := run("list", "--json").finish(0); !strings.Contains(output, `"claude": "personal"`) ||
		!strings.Contains(output, `"codex": "other"`) || !strings.Contains(output, `"work"`) {
		t.Fatal("restore did not preserve the saved profile and merge defaults")
	}
	c = run("restore", backup)
	c.reply("Password for backup: ", backupPassword)
	if !strings.Contains(c.finish(1), "already exists") {
		t.Fatal("restore would overwrite an existing profile")
	}
	c = run("claude", "--", "--help", "two words")
	c.reply("Password for claude/personal: ", nextPassword)
	c.finish(17)

	output, err := exec.Command(aisg, "remove", "claude", "personal").CombinedOutput()
	if err == nil || !bytes.Contains(output, []byte("requires confirmation")) {
		t.Fatal("noninteractive removal should require --yes")
	}
	c = run("remove", "claude", "personal")
	c.reply("[y/N] ", "")
	c.finish(130)
	if !strings.Contains(run("list", "--json").finish(0), "personal") {
		t.Fatal("declining confirmation removed the profile")
	}
	c = run("remove", "claude", "personal")
	c.reply("[y/N] ", "yes")
	c.finish(0)
	if strings.Contains(run("list", "--json").finish(0), "personal") {
		t.Fatal("confirmed removal did not remove the profile")
	}
}
