package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

var providers = []string{"claude", "codex", "opencode", "agy"}
var profileName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,47}$`)
var errProfileExists = errors.New("profile already exists; use 'aisg login' to sign in again")
var errProfileInUse = errors.New("profile is already in use")

type index struct {
	Version  int                 `json:"version"`
	Profiles map[string][]string `json:"profiles"`
	Defaults map[string]string   `json:"defaults"`
}

type store struct{ root string }

func openStore() (store, error) {
	s, err := locateStore()
	if err != nil {
		return store{}, err
	}
	return s, privateDir(s.root)
}

func locateStore() (store, error) {
	root := os.Getenv("AIS_HOME")
	if root == "" || root == "~" || strings.HasPrefix(root, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return store{}, err
		}
		if root == "" {
			root = filepath.Join(home, ".local", "share", "ai-account-switcher")
		} else {
			root = filepath.Join(home, strings.TrimPrefix(root, "~"))
		}
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return store{}, err
	}
	return store{root}, nil
}

func privateDir(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	dir, err := openFile(path, unix.O_RDONLY|unix.O_DIRECTORY)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Chmod(0700)
}

func openFile(path string, flags int) (*os.File, error) {
	fd, err := unix.Open(path, flags|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0600)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(fd), path)
	if flags&unix.O_DIRECTORY == 0 {
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			f.Close()
			if err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("expected a regular file at %s", path)
		}
	}
	return f, nil
}

func lock(path string, nonblocking bool) (*os.File, error) {
	return acquireLock(path, unix.O_CREAT|unix.O_RDWR, nonblocking)
}

func acquireLock(path string, openFlags int, nonblocking bool) (*os.File, error) {
	f, err := openFile(path, openFlags)
	if err != nil {
		return nil, err
	}
	flags := unix.LOCK_EX
	if nonblocking {
		flags |= unix.LOCK_NB
	}
	if err := unix.Flock(int(f.Fd()), flags); err != nil {
		f.Close()
		if nonblocking && errors.Is(err, unix.EWOULDBLOCK) {
			return nil, errProfileInUse
		}
		return nil, err
	}
	return f, nil
}

func writePrivate(path string, data []byte) error {
	return commitPrivate(path, data, true)
}

func commitPrivate(path string, data []byte, replace bool) error {
	if replace {
		if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
			return fmt.Errorf("refusing to replace non-regular file %s", path)
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".write-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if replace {
		err = os.Rename(tmp.Name(), path)
	} else {
		err = os.Link(tmp.Name(), path)
	}
	if err != nil {
		return err
	}
	return syncDir(dir)
}

func syncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func removeCredential(path string) error {
	if err := os.Remove(path); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}

func (s store) directory(provider, name string) (string, error) {
	dir, err := s.profilePath(provider, name)
	if err != nil {
		return "", err
	}
	if err := privateDir(filepath.Dir(dir)); err != nil {
		return "", err
	}
	if _, err := os.Lstat(removalPath(dir)); err == nil {
		return "", fmt.Errorf("profile removal is pending; retry 'aisg remove %s %s'", provider, name)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if _, err := os.Lstat(filepath.Join(dir, restoreMarker)); err == nil {
		data, err := s.readIndex()
		if err != nil {
			return "", err
		}
		if !slices.Contains(data.Profiles[provider], name) {
			return "", fmt.Errorf("restore is pending for %s/%s; retry 'aisg restore' with the original backup", provider, name)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return dir, privateDir(dir)
}

func (s store) profilePath(provider, name string) (string, error) {
	if !slices.Contains(providers, provider) || !profileName.MatchString(name) {
		return "", errors.New("invalid provider or profile name")
	}
	return filepath.Join(s.root, provider, name), nil
}

func (s store) lockProfile(provider, name string, requireRegistered bool) (string, *os.File, error) {
	indexGuard, err := s.lockIndex()
	if err != nil {
		return "", nil, err
	}
	defer indexGuard.Close()
	if requireRegistered {
		data, err := s.readIndex()
		if err != nil {
			return "", nil, err
		}
		if !slices.Contains(data.Profiles[provider], name) {
			return "", nil, fmt.Errorf("unknown %s profile; see 'aisg list'", provider)
		}
	}
	dir, err := s.directory(provider, name)
	if err != nil {
		return "", nil, err
	}
	guard, err := lock(filepath.Join(dir, ".credentials.lock"), true)
	return dir, guard, err
}

func (s store) readIndex() (index, error) {
	path := filepath.Join(s.root, "profiles.json")
	data := index{1, make(map[string][]string), make(map[string]string)}
	for _, provider := range providers {
		data.Profiles[provider] = []string{}
	}
	raw, err := readFile(path, false)
	if err != nil || raw == nil {
		return data, err
	}
	data = index{}
	if json.Unmarshal(raw, &data) != nil {
		return data, errInvalidIndex
	}
	return data, data.validate()
}

var errInvalidIndex = errors.New("profile index is invalid; restore profiles.json from a backup")

func (data index) validate() error {
	if data.Version != 1 || data.Defaults == nil || data.Profiles["claude"] == nil || data.Profiles["codex"] == nil {
		return errInvalidIndex
	}
	for provider, names := range data.Profiles {
		if !slices.Contains(providers, provider) || names == nil {
			return errInvalidIndex
		}
		seen := map[string]bool{}
		for _, name := range names {
			if !profileName.MatchString(name) || seen[name] {
				return errInvalidIndex
			}
			seen[name] = true
		}
	}
	for provider, name := range data.Defaults {
		if !slices.Contains(data.Profiles[provider], name) {
			return errInvalidIndex
		}
	}
	for _, provider := range providers {
		if _, ok := data.Profiles[provider]; !ok {
			data.Profiles[provider] = []string{}
		}
	}
	return nil
}

func (s store) updateIndex(update func(*index) error) error {
	guard, err := s.lockIndex()
	if err != nil {
		return err
	}
	defer guard.Close()
	data, err := s.readIndex()
	if err != nil {
		return err
	}
	if err := update(&data); err != nil {
		return err
	}
	return s.writeIndex(data)
}

func (s store) lockIndex() (*os.File, error) {
	return lock(filepath.Join(s.root, ".lock"), false)
}

func (s store) writeIndex(data index) error {
	raw, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	return writePrivate(filepath.Join(s.root, "profiles.json"), append(raw, '\n'))
}

func (s store) add(provider, name string) error {
	return s.updateIndex(func(data *index) error {
		if slices.Contains(data.Profiles[provider], name) {
			return errProfileExists
		}
		if _, err := s.directory(provider, name); err != nil {
			return err
		}
		data.Profiles[provider] = append(data.Profiles[provider], name)
		if data.Defaults[provider] == "" {
			data.Defaults[provider] = name
		}
		return nil
	})
}
