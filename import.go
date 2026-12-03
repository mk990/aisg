package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const claudeAuthFile = ".credentials.json"

type claudeAccount struct {
	OAuth json.RawMessage `json:"claudeAiOauth"`
}

func (c claudeAccount) valid() bool {
	var oauth struct {
		AccessToken string `json:"accessToken"`
	}
	return json.Unmarshal(c.OAuth, &oauth) == nil && validToken(oauth.AccessToken)
}

func validClaudeAuth(data []byte) bool {
	var c claudeAccount
	return json.Unmarshal(data, &c) == nil && c.valid()
}

func currentAccount(provider string) ([]byte, error) {
	if provider == "opencode" {
		return exportOpenCode()
	}
	if provider == "agy" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		data, err := readFile(filepath.Join(home, agyCredentialFile), false)
		if err != nil {
			return nil, err
		}
		if !validAgyAuth(data) {
			return nil, errors.New("no file-based Antigravity CLI login; use 'aisg add agy NAME' to sign in")
		}
		return data, nil
	}
	if provider == "claude" {
		if token := os.Getenv("CLAUDE_CODE_OAUTH_TOKEN"); token != "" {
			if !validToken(token) {
				return nil, errors.New("CLAUDE_CODE_OAUTH_TOKEN does not contain a Claude subscription token")
			}
			return []byte(token), nil
		}
		if runtime.GOOS != "linux" {
			return nil, errors.New("importing Claude's stored login requires a file-based Linux or WSL sign-in; use 'aisg add claude NAME' for a Keychain-backed login")
		}
	}
	dir, file := os.Getenv("CODEX_HOME"), "auth.json"
	if provider == "claude" {
		var override bool
		dir, override = os.LookupEnv("CLAUDE_SECURESTORAGE_CONFIG_DIR")
		if !override {
			dir = os.Getenv("CLAUDE_CONFIG_DIR")
		}
		file = claudeAuthFile
	}
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		dir = filepath.Join(home, "."+provider)
	}
	path := filepath.Join(dir, file)
	data, err := readFile(path, false)
	if err != nil {
		return nil, err
	}
	if data == nil {
		return nil, fmt.Errorf("no file-based %s login at %s; use 'aisg add %s NAME' to sign in", provider, path, provider)
	}
	if provider == "claude" {
		defer clear(data)
		var account claudeAccount
		if json.Unmarshal(data, &account) != nil || !account.valid() {
			return nil, errors.New("the local Claude credentials file does not contain a Claude subscription login")
		}
		// Copy the subscription record only. Other entries may belong to MCP servers.
		defer clear(account.OAuth)
		return json.Marshal(account)
	}

	var account struct {
		Mode   string `json:"auth_mode"`
		Tokens struct {
			AccessToken string `json:"access_token"`
		} `json:"tokens"`
	}
	if json.Unmarshal(data, &account) != nil || strings.TrimSpace(account.Tokens.AccessToken) == "" ||
		(account.Mode != "" && account.Mode != "chatgpt") {
		clear(data)
		return nil, errors.New("the local Codex auth.json does not contain a ChatGPT subscription login")
	}
	return data, nil
}

func (a app) importAccount(s store, op action) error {
	data, err := currentAccount(op.provider)
	if err != nil {
		return err
	}
	defer clear(data)
	dir, guard, err := s.lockProfile(op.provider, op.name, false)
	if err != nil {
		return err
	}
	defer guard.Close()
	path, vaultPath := credentialPaths(dir, op.provider)
	files := []string{path, vaultPath}
	if op.provider == "claude" {
		files = append(files, filepath.Join(dir, claudeAuthFile))
	}
	for _, file := range files {
		if _, err := os.Lstat(file); err == nil {
			return errors.New("profile already has credentials; choose a different profile name")
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	profile := op.provider + "/" + op.name
	v, _, err := a.openVault(vaultPath, profile, nil)
	if err != nil {
		return err
	}
	if err := s.add(op.provider, op.name); err != nil && !errors.Is(err, errProfileExists) {
		return err
	}
	if err := v.save(data); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "Imported the local %s login into %s.\n", op.provider, profile)
	return nil
}
