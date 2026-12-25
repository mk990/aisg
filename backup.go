package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

const backupContext = "backup"
const restoreMarker = ".restore-pending"

type profileBackup struct {
	Version int               `json:"version"`
	Index   index             `json:"index"`
	Vaults  map[string][]byte `json:"vaults"`
}

func (a app) backup(s store, path string) error {
	if exists, err := pathExists(path); err != nil {
		return err
	} else if exists {
		return fmt.Errorf("backup destination already exists: %s", path)
	}
	snapshot, err := s.backupProfiles()
	if err != nil {
		return err
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	defer clear(data)
	v, _, err := a.openVault(path, backupContext, nil)
	if err != nil {
		return err
	}
	if err := commitPrivate(path, v.seal(data), false); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "Saved encrypted backup to %s.\n", path)
	return nil
}

func (s store) backupProfiles() (profileBackup, error) {
	var snapshot profileBackup
	indexGuard, err := s.lockIndex()
	if err != nil {
		return snapshot, err
	}
	defer indexGuard.Close()
	data, err := s.readIndex()
	if err != nil {
		return snapshot, err
	}
	snapshot = profileBackup{1, data, make(map[string][]byte)}
	for _, provider := range providers {
		for _, name := range data.Profiles[provider] {
			dir := filepath.Join(s.root, provider, name)
			profile := provider + "/" + name
			state, err := inspectProfile(dir, provider)
			if err != nil {
				return snapshot, fmt.Errorf("%s: %w", profile, err)
			}
			switch state {
			case stateInUse:
				return snapshot, fmt.Errorf("%s is in use; close it before backing up", profile)
			case stateRecovery:
				return snapshot, fmt.Errorf("%s needs recovery; run 'aisg encrypt %s %s' before backing up", profile, provider, name)
			case stateRemoval:
				return snapshot, fmt.Errorf("%s is pending removal; rerun 'aisg remove %s %s' before backing up", profile, provider, name)
			case stateInvalid:
				return snapshot, fmt.Errorf("%s has an invalid credential vault", profile)
			}
			_, sealed := credentialPaths(dir, provider)
			raw, err := readFile(sealed, false)
			if err != nil {
				return snapshot, err
			}
			if raw != nil {
				snapshot.Vaults[profile] = raw
			}
		}
	}
	return snapshot, nil
}

func (a app) restore(s store, path string) error {
	raw, err := readFile(path, false)
	if err != nil {
		return err
	}
	if raw == nil {
		return fmt.Errorf("backup does not exist: %s", path)
	}
	_, data, err := a.openVault(path, backupContext, raw)
	defer clear(data)
	if err != nil {
		return err
	}
	var snapshot profileBackup
	if json.Unmarshal(data, &snapshot) != nil || !snapshot.valid() {
		return errors.New("invalid profile backup")
	}
	digest := sha256.Sum256(data)
	count, err := s.restoreProfiles(snapshot, hex.EncodeToString(digest[:]))
	if err != nil {
		return err
	}
	fmt.Fprintf(a.out, "Restored %d profile(s) from %s.\n", count, path)
	return nil
}

func (b profileBackup) valid() bool {
	if b.Version != 1 || b.Index.validate() != nil || b.Vaults == nil {
		return false
	}
	expected := make(map[string]bool)
	for provider, names := range b.Index.Profiles {
		for _, name := range names {
			expected[provider+"/"+name] = true
		}
	}
	for profile, raw := range b.Vaults {
		if !expected[profile] || !hasVaultHeader(raw) {
			return false
		}
	}
	return true
}

type restoredProfile struct {
	dir, provider string
	marker        []byte
	vault         []byte
}

func (s store) restoreProfiles(snapshot profileBackup, transaction string) (int, error) {
	indexGuard, err := s.lockIndex()
	if err != nil {
		return 0, err
	}
	defer indexGuard.Close()
	data, err := s.readIndex()
	if err != nil {
		return 0, err
	}
	var targets []restoredProfile
	for _, provider := range providers {
		if _, err := existingDir(filepath.Join(s.root, provider)); err != nil {
			return 0, err
		}
		for _, name := range snapshot.Index.Profiles[provider] {
			profile := provider + "/" + name
			if slices.Contains(data.Profiles[provider], name) {
				return 0, fmt.Errorf("profile %s already exists; restore did not overwrite it", profile)
			}
			target := restoredProfile{
				dir: filepath.Join(s.root, provider, name), provider: provider,
				marker: []byte(transaction + " " + profile + "\n"), vault: snapshot.Vaults[profile],
			}
			if _, err := target.alreadyStaged(); err != nil {
				return 0, err
			}
			targets = append(targets, target)
		}
		data.Profiles[provider] = append(data.Profiles[provider], snapshot.Index.Profiles[provider]...)
		if data.Defaults[provider] == "" && snapshot.Index.Defaults[provider] != "" {
			data.Defaults[provider] = snapshot.Index.Defaults[provider]
		}
	}
	for _, target := range targets {
		if err := target.stage(); err != nil {
			return 0, fmt.Errorf("staging %s: %w", target.dir, err)
		}
	}
	if err := s.writeIndex(data); err != nil {
		return 0, err
	}
	var cleanup error
	for _, target := range targets {
		if err := os.Remove(filepath.Join(target.dir, restoreMarker)); err != nil && !errors.Is(err, os.ErrNotExist) {
			cleanup = errors.Join(cleanup, err)
		}
	}
	if cleanup != nil {
		return len(targets), fmt.Errorf("restored %d profile(s), but could not remove restore markers: %w", len(targets), cleanup)
	}
	return len(targets), nil
}

func (p restoredProfile) alreadyStaged() (bool, error) {
	pending, err := pathExists(removalPath(p.dir))
	if err != nil {
		return false, err
	}
	if pending {
		return false, fmt.Errorf("profile removal is pending at %s; complete it before restoring", p.dir)
	}
	info, err := existingDir(p.dir)
	if err != nil || info == nil {
		return false, err
	}
	storedMarker, err := readFile(filepath.Join(p.dir, restoreMarker), false)
	if err != nil {
		return false, err
	}
	if !bytes.Equal(p.marker, storedMarker) {
		return false, fmt.Errorf("profile directory already exists: %s", p.dir)
	}
	_, sealed := credentialPaths(p.dir, p.provider)
	existingVault, err := readFile(sealed, false)
	if err != nil {
		return false, err
	}
	if !bytes.Equal(p.vault, existingVault) {
		return false, fmt.Errorf("staged profile differs from this backup: %s", p.dir)
	}
	return true, nil
}

func (p restoredProfile) stage() error {
	// Check again since an earlier target could alias this directory on a
	// case-insensitive filesystem.
	staged, err := p.alreadyStaged()
	if err != nil || staged {
		return err
	}
	parent := filepath.Dir(p.dir)
	if err := privateDir(parent); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(parent, ".restore-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := writePrivate(filepath.Join(tmp, restoreMarker), p.marker); err != nil {
		return err
	}
	if p.vault != nil {
		_, sealed := credentialPaths(tmp, p.provider)
		if err := writePrivate(sealed, p.vault); err != nil {
			return err
		}
	}
	if err := os.Rename(tmp, p.dir); err != nil {
		return err
	}
	return syncDir(parent)
}
