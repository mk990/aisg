# aisg

`aisg` launches Claude Code, Codex, OpenCode, or Google Antigravity CLI with the account you choose. Each profile has a separate password, configuration, and session history. The switcher builds to a single Go executable for Linux, macOS, and WSL.

## Install

Use Go 1.24 or newer. Install the CLIs you want to use. [Claude Code](https://code.claude.com/docs/en/setup) · [Codex CLI](https://developers.openai.com/codex/cli) · [OpenCode v2](https://opencode.ai/docs) · [Antigravity CLI](https://antigravity.google/docs/getting-started)

Install or update `aisg` from GitHub with Go.

```sh
go install github.com/mk990/aisg@latest
aisg doctor
```

If your shell cannot find `aisg`, add the directory shown by `go env GOBIN` to your `PATH`. If that setting is empty, Go uses `$(go env GOPATH)/bin`.

### Build from a local checkout

```sh
CGO_ENABLED=0 go build -o aisg .
mkdir -p ~/.local/bin
install -m 755 aisg ~/.local/bin/aisg
aisg doctor
```

Add `~/.local/bin` to your `PATH` if needed.

### Bash and Fish completion

For Bash, add this line to `~/.bashrc`.

```bash
source <(aisg completion bash)
```

For Fish, install the script in your completions directory.

```fish
mkdir -p ~/.config/fish/completions
aisg completion fish > ~/.config/fish/completions/aisg.fish
```

### Zsh completion

Add this to `~/.zshrc` after your completion setup, or run it in the current shell:

```zsh
eval "$(aisg completion zsh)"
```

For autoloading through `fpath`, install the completion file instead.

```sh
mkdir -p ~/.zsh/completions
aisg completion zsh > ~/.zsh/completions/_aisg
```

In `~/.zshrc`, add the completion directory to `fpath` before `compinit`. If your configuration already runs `compinit`, add only the first line before that call.

```zsh
fpath=("$HOME/.zsh/completions" $fpath)
autoload -Uz compinit
compinit
```

Open a new Zsh shell to complete commands, flags, and saved profile names. Type `aisg codex ` with a trailing space and press Tab to complete a saved account as `--profile NAME`.

## Add and switch accounts

```sh
aisg add claude personal
aisg add claude work --paste
aisg add codex personal
aisg add codex work --device-code
aisg add opencode work
aisg add agy personal
aisg list
aisg switch codex work
aisg codex
aisg codex work
aisg claude --profile work
aisg codex --pick -- exec "Review this project"
aisg opencode --profile work
aisg agy --profile personal
```

On first sign-in, choose a profile password and enter it again to confirm. Later sign-ins and launches prompt for that password in the terminal with input hidden. Use a unique passphrase and keep a copy in your password manager. Resetting a forgotten password requires signing in again under a fresh profile.

Claude runs `claude setup-token` and asks you to paste the token it generates. Use `--paste` if you already have one and `aisg login claude NAME` when it expires. Codex starts its regular ChatGPT sign-in by default. OpenCode opens its `auth login` picker. Antigravity CLI opens its own Google sign-in. Finish sign-in and exit Antigravity CLI to save it. To change the Google account in an existing profile, run `aisg login agy NAME` and use `/logout`, then sign in again inside Antigravity CLI. All providers support `--no-login` when you only want to create a profile. [Claude Code authentication](https://code.claude.com/docs/en/authentication) · [Codex authentication](https://developers.openai.com/codex/auth) · [OpenCode authentication](https://opencode.ai/docs/cli/providers) · [Antigravity authentication](https://antigravity.google/docs/install)

The first profile for each provider becomes its default. Run `aisg` for the provider and profile picker, or `aisg switch PROVIDER` for a provider's default picker. Use `aisg PROVIDER NAME`, `--profile NAME`, or `--pick` to choose an account for a single launch. Put provider arguments after `--`, as in `aisg codex -- exec "Review this project"`.

In the picker, use ↑ and ↓ to cycle through choices, then press Enter. You can also type a name or number. Escape or Ctrl+C cancels. The current default has a star. Run `aisg` and select `+ Add account` to create a profile and start sign-in. In a basic terminal (`TERM=dumb`), enter a name or number, or type `q` to cancel.

### JSON reports

- `aisg list --json` returns the profile index with version, profiles, and defaults.
- `aisg status --json` returns an array with provider, name, default, and status for each profile.
- `aisg doctor --json` returns the storage directory, Go version, and a providers object mapping each CLI to its executable path or `null`. It exits with status 1 if any CLI is missing, even when the report was written successfully.

### Codex device-code sign-in

Run `aisg add codex NAME --device-code` to create a profile, or `aisg login codex NAME --device-code` to sign in again. Open the URL Codex prints in a browser on any device and enter the one-time code. Enable device-code login in your ChatGPT security settings or have your workspace administrator enable it. `--device` is an alias for `--device-code`. [Codex device-code authentication](https://developers.openai.com/codex/auth#login-on-headless-devices)

## Import a sign-in from this device

```sh
aisg import claude personal
aisg import codex work
aisg import opencode work
aisg import agy personal
```

Give each import a new profile name or one created with `--no-login`, then choose an encryption password. Codex imports a ChatGPT sign-in from `$CODEX_HOME/auth.json` (default `~/.codex/auth.json`). On Linux and WSL, Claude imports the subscription login from `~/.claude/.credentials.json` or the configured credential directory. If `CLAUDE_CODE_OAUTH_TOKEN` is set, Claude imports that token instead. For logins stored only in an OS keyring, use `aisg add PROVIDER NAME` to sign in separately. [Claude Code credential storage](https://code.claude.com/docs/en/authentication#credential-management) · [Codex credential storage](https://developers.openai.com/codex/auth)

OpenCode imports the saved integrations returned by its `auth export` command. Antigravity CLI can import an existing file-based login from `~/.gemini/antigravity-cli/antigravity-oauth-token`. [OpenCode CLI reference](https://opencode.ai/docs/cli/commands)

Import leaves the original login in place. For OAuth accounts, the two copies initially share a refresh token. Using either copy can rotate that token and require the other copy to sign in again.

## Remove a profile

```sh
aisg remove codex work
```

This asks you to confirm deletion of the named profile's encrypted credentials, settings, and local history. Use `aisg remove codex work --yes` for scripts. Close any running session for the profile first. If you remove the default, the first remaining profile for that provider becomes its default. If a removal is interrupted, rerun the same command to finish it.

## Check profile status and change a password

```sh
aisg status
aisg status --json
aisg passwd codex work
```

`status` shows defaults and reports whether a profile has a saved credential, needs sign-in, is in use, or needs local recovery. It inspects local files without prompting for passwords or contacting providers. A saved credential may still have expired.

`passwd` asks for the current password and the new password twice. The new password protects the existing credentials, so you can keep using the same account. Backups made before the change still contain the vault encrypted with its old profile password.

## Back up and restore profiles

```sh
aisg backup profiles.aisg
aisg restore profiles.aisg
```

Choose a password for the backup itself and keep it with the original profile passwords. The archive encrypts profile names, defaults, and their existing credential vaults. OpenCode history is included because it lives in its encrypted database. Other settings and session files live outside the credential vaults.

Close running profiles and run `aisg encrypt PROVIDER NAME` for any profile marked as needing recovery before backing up. Restoring adds saved profiles to the current store, keeps existing defaults, and uses the backed-up default when a provider has none. Restore refuses a profile name that already exists for the same provider. If restore is interrupted, retry with the same archive.

## Credential storage and migration

The default store is `~/.local/share/ai-account-switcher`. Set `AIS_HOME` to a dedicated private directory to relocate it. Profile names and defaults are in `profiles.json`, and the account credentials are encrypted with AES-256-GCM using keys derived from the profile passwords with PBKDF2-HMAC-SHA256. Configuration and session history remain readable in their respective profile directories.

- Claude credentials are stored in `claude/NAME/token.enc`. The launcher passes a setup token to Claude Code through its process environment. For an imported Claude sign-in, it restores a private `.credentials.json` during the session, re-encrypts any refreshed credentials on exit, and removes the plaintext. If a forced shutdown leaves that file behind, run `aisg encrypt claude NAME` once Claude Code has stopped.
- Codex credentials are stored in `codex/NAME/auth.json.enc`. During login or a session, Codex reads and updates a private plaintext `auth.json`. On exit, the switcher saves any refreshed credentials to the encrypted file and removes the plaintext file. A forced kill or power loss can leave that file behind. Once the Codex process exits, run `aisg encrypt codex NAME` to recover and encrypt it. One wrapped Codex session can use a profile at a time.
- OpenCode uses a private server and a per-profile SQLite database. The database, including saved integrations and conversation history, is encrypted in `opencode/NAME/opencode.db.enc` between sessions. After an interrupted exit, run `aisg encrypt opencode NAME` once OpenCode has stopped. [OpenCode database storage](https://opencode.ai/docs/cli/providers#storage)
- Antigravity CLI uses a separate home directory and file-based Google sign-in for each profile. Its token is encrypted in `agy/NAME/antigravity-oauth-token.enc` between sessions. After an interrupted exit, run `aisg encrypt agy NAME` once Antigravity CLI has stopped.

The Go version reads the Python version's profile index and directories. Use `aisg encrypt PROVIDER NAME` to migrate a saved plaintext credential without starting the provider. Launching a profile also migrates valid legacy credentials. Use the Go version for migrated profiles, since the Python version expects plaintext files.

## Tests

```sh
go test ./...
go vet ./...
```

Portable tests cover profile locking, backup and restore, invalid indexes, picker input, JSON reports, and completion candidates on macOS and Linux. On Linux the end-to-end tests use a pseudo-terminal, a temporary profile store, and fake provider CLIs. They run without real accounts or network requests.

## Releases

The GitHub Actions workflow publishes a prerelease for each commit pushed to `master`, using the tag `master-<commit-sha>`. Push a tag such as `v1.2.0` to publish a regular release. Each release includes Linux and macOS binaries for x86-64 and ARM64, along with SHA-256 checksums.

## License

This Go rewrite is licensed under [GNU GPL version 3](LICENSE). It is based on [thjuels/ai-account-switcher](https://github.com/thjuels/ai-account-switcher), whose MIT copyright and license are preserved in [LICENSE.upstream](LICENSE.upstream).
