package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"text/tabwriter"

	"golang.org/x/sys/unix"
)

const (
	stateSaved      = "saved"
	stateNeedsLogin = "needs login"
	stateRecovery   = "recovery needed"
	stateRemoval    = "removal pending"
	stateInvalid    = "invalid vault"
	stateInUse      = "in use"
)

type profileStatus struct {
	Provider string `json:"provider"`
	Name     string `json:"name"`
	Default  bool   `json:"default"`
	State    string `json:"status"`
}

func pathExists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// The caller holds the index lock, so a profile with no lock file cannot
// become active while it is inspected.
func lockExistingProfile(dir string) (*os.File, error) {
	guard, err := acquireLock(filepath.Join(dir, ".credentials.lock"), unix.O_RDWR, true)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return guard, err
}

func credentialState(dir, provider string) (string, error) {
	pending, err := pathExists(removalPath(dir))
	if err != nil {
		return "", err
	}
	if pending {
		return stateRemoval, nil
	}
	path, sealed := credentialPaths(dir, provider)
	live := []string{path}
	switch provider {
	case "claude":
		live = append(live, filepath.Join(dir, claudeAuthFile))
	case "opencode":
		live = append(live, filepath.Join(dir, openCodeStagingDir))
	}
	for _, path := range live {
		present, err := pathExists(path)
		if err != nil {
			return "", err
		}
		if present {
			return stateRecovery, nil
		}
	}
	f, err := openFile(sealed, unix.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		return stateNeedsLogin, nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	var magic [len(vaultMagic)]byte
	if info.Size() < int64(emptyVaultSize) {
		return stateInvalid, nil
	}
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return "", err
	}
	if !bytes.Equal(magic[:], []byte(vaultMagic)) {
		return stateInvalid, nil
	}
	if info.Size() == int64(emptyVaultSize) {
		return stateNeedsLogin, nil
	}
	return stateSaved, nil
}

func inspectProfile(dir, provider string) (string, error) {
	if _, err := existingDir(filepath.Dir(dir)); err != nil {
		return "", err
	}
	if _, err := existingDir(dir); err != nil {
		return "", err
	}
	guard, err := lockExistingProfile(dir)
	if errors.Is(err, errProfileInUse) {
		return stateInUse, nil
	}
	if err != nil {
		return "", err
	}
	if guard != nil {
		defer guard.Close()
	}
	return credentialState(dir, provider)
}

func (a app) status(s store, asJSON bool) error {
	indexGuard, err := s.lockIndex()
	if err != nil {
		return err
	}
	defer indexGuard.Close()
	data, err := s.readIndex()
	if err != nil {
		return err
	}
	profiles := []profileStatus{}
	for _, provider := range providers {
		for _, name := range data.Profiles[provider] {
			state, err := inspectProfile(filepath.Join(s.root, provider, name), provider)
			if err != nil {
				return fmt.Errorf("%s/%s: %w", provider, name, err)
			}
			profiles = append(profiles, profileStatus{provider, name, data.Defaults[provider] == name, state})
		}
	}
	if asJSON {
		encoder := json.NewEncoder(a.out)
		encoder.SetIndent("", "  ")
		return encoder.Encode(profiles)
	}
	if len(profiles) == 0 {
		fmt.Fprintln(a.out, "No profiles. Run: aisg add PROVIDER NAME")
		return nil
	}
	output := tabwriter.NewWriter(a.out, 0, 0, 2, ' ', 0)
	for _, profile := range profiles {
		marker := " "
		if profile.Default {
			marker = "*"
		}
		fmt.Fprintf(output, "%s %s\t%s\t%s\n", marker, profile.Provider, profile.Name, profile.State)
	}
	return output.Flush()
}
