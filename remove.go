package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/term"
)

func (a app) confirmRemoval(provider, name string) error {
	if !term.IsTerminal(int(a.in.Fd())) {
		return errors.New("profile removal requires confirmation; use --yes for noninteractive removal")
	}
	fmt.Fprintf(a.err, "Delete %s/%s and its saved credentials, settings, and history? [y/N] ", provider, name)
	answer, err := a.input.ReadString('\n')
	if err != nil {
		return err
	}
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return nil
	default:
		return cancelled
	}
}

func removalPath(dir string) string {
	return filepath.Join(filepath.Dir(dir), ".removing-"+filepath.Base(dir))
}

func existingDir(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("expected a directory at %s", path)
	}
	return info, nil
}

func (s store) remove(provider, name string) error {
	dir, err := s.profilePath(provider, name)
	if err != nil {
		return err
	}
	indexGuard, err := s.lockIndex()
	if err != nil {
		return err
	}
	defer indexGuard.Close()

	data, err := s.readIndex()
	if err != nil {
		return err
	}
	names := data.Profiles[provider]
	position := slices.Index(names, name)
	parent := filepath.Dir(dir)
	parentInfo, err := existingDir(parent)
	if err != nil {
		return err
	}
	pending := removalPath(dir)
	staged, err := existingDir(pending)
	if err != nil {
		return err
	}
	if position < 0 && staged == nil {
		return fmt.Errorf("unknown %s profile; see 'aisg list'", provider)
	}

	current, err := existingDir(dir)
	if err != nil {
		return err
	}
	if staged != nil && current != nil {
		return errors.New("profile directory and pending removal both exist; resolve the storage conflict before retrying")
	}
	if current != nil {
		for _, other := range names {
			if other == name || !strings.EqualFold(other, name) {
				continue
			}
			info, err := existingDir(filepath.Join(parent, other))
			if err != nil {
				return err
			}
			if info != nil && os.SameFile(info, current) {
				return fmt.Errorf("profiles %q and %q share a directory; refusing to remove it", name, other)
			}
		}

		guard, err := lock(filepath.Join(dir, ".credentials.lock"), true)
		if err != nil {
			return err
		}
		defer guard.Close()
		// Stage the directory before changing the index so retries can only
		// finish this removal. A new profile cannot inherit those credentials.
		if err := os.Rename(dir, pending); err != nil {
			return err
		}
	}
	if parentInfo != nil {
		if err := syncDir(parent); err != nil {
			return err
		}
	}
	if position >= 0 {
		names = slices.Delete(names, position, position+1)
		data.Profiles[provider] = names
		if len(names) == 0 {
			delete(data.Defaults, provider)
		} else if data.Defaults[provider] == name {
			data.Defaults[provider] = names[0]
		}
		if err := s.writeIndex(data); err != nil {
			return err
		}
	}
	if parentInfo == nil {
		return nil
	}
	if err := os.RemoveAll(pending); err != nil {
		return fmt.Errorf("could not finish deleting %s; retry 'aisg remove %s %s': %w", pending, provider, name, err)
	}
	return syncDir(parent)
}
