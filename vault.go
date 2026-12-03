package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

const vaultMagic = "AIS\x01"
const saltSize = 16
const iterations = 600_000
const vaultHeaderSize = len(vaultMagic) + saltSize
const emptyVaultSize = vaultHeaderSize + 12 + 16 // GCM nonce and authentication tag.

type vault struct {
	path   string
	header []byte
	aad    []byte
	cipher cipher.AEAD
}

func readFile(path string, credential bool) ([]byte, error) {
	f, err := openFile(path, unix.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if credential {
		if err := f.Chmod(0600); err != nil {
			return nil, err
		}
	}
	return io.ReadAll(f)
}

func password(in, out *os.File, prompt string) ([]byte, error) {
	fd := int(in.Fd())
	if !term.IsTerminal(fd) {
		return nil, errors.New("secret entry requires a terminal on stdin")
	}
	signals, stop := providerSignals()
	defer stop()
	state, err := term.MakeRaw(fd)
	if err != nil {
		return nil, err
	}
	done := make(chan struct{})
	defer close(done)
	defer term.Restore(fd, state)
	go func() {
		select {
		case received := <-signals:
			_ = term.Restore(fd, state)
			os.Exit(128 + int(received.(syscall.Signal)))
		case <-done:
		}
	}()
	tty := term.NewTerminal(struct {
		io.Reader
		io.Writer
	}{in, out}, "")
	secret, err := tty.ReadPassword(prompt)
	if err != nil {
		fmt.Fprint(out, "\r\n")
	}
	return []byte(secret), err
}

func (a app) openVault(path, profile string, raw []byte) (vault, []byte, error) {
	var v vault
	v.path = path
	if raw != nil && !hasVaultHeader(raw) {
		return v, nil, errors.New("unsupported or damaged credential vault")
	}
	label := "Password for " + profile + ": "
	if raw == nil {
		label = "Create password for " + profile + ": "
	}
	secret, err := password(a.in, a.err, label)
	if err != nil {
		return v, nil, err
	}
	defer clear(secret)
	if len(secret) == 0 {
		return v, nil, errors.New("password cannot be empty")
	}
	if raw == nil {
		confirmation, err := password(a.in, a.err, "Confirm password: ")
		defer clear(confirmation)
		if err != nil {
			return v, nil, err
		}
		if !bytes.Equal(secret, confirmation) {
			return v, nil, errors.New("passwords do not match")
		}
		v.header = make([]byte, vaultHeaderSize)
		copy(v.header, vaultMagic)
		if _, err := rand.Read(v.header[len(vaultMagic):]); err != nil {
			return v, nil, err
		}
	} else {
		v.header = raw[:vaultHeaderSize]
	}
	v.aad = append(bytes.Clone(v.header), profile...)
	key, err := pbkdf2.Key(sha256.New, string(secret), v.header[len(vaultMagic):], iterations, 32)
	if err != nil {
		return v, nil, err
	}
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return v, nil, err
	}
	v.cipher, err = cipher.NewGCMWithRandomNonce(block)
	if err != nil || raw == nil {
		return v, nil, err
	}
	plain, err := v.cipher.Open(nil, nil, raw[vaultHeaderSize:], v.aad)
	if err != nil {
		return v, nil, errors.New("incorrect password or damaged credential vault")
	}
	return v, plain, nil
}

func (v vault) save(data []byte) error {
	return writePrivate(v.path, v.seal(data))
}

func (v vault) seal(data []byte) []byte {
	return v.cipher.Seal(bytes.Clone(v.header), nil, data, v.aad)
}

func hasVaultHeader(raw []byte) bool {
	return len(raw) >= emptyVaultSize && bytes.HasPrefix(raw, []byte(vaultMagic))
}

func (a app) changePassword(s store, provider, name string) error {
	dir, guard, err := s.lockProfile(provider, name, true)
	if err != nil {
		return err
	}
	defer guard.Close()
	_, path := credentialPaths(dir, provider)
	raw, err := readFile(path, true)
	if err != nil {
		return err
	}
	if raw == nil {
		return fmt.Errorf("profile has no encrypted credentials; run 'aisg login %s %s' or 'aisg encrypt %s %s' first", provider, name, provider, name)
	}
	profile := provider + "/" + name
	_, data, err := a.openVault(path, profile, raw)
	defer clear(data)
	if err != nil {
		return err
	}
	replacement, _, err := a.openVault(path, profile, nil)
	if err != nil {
		return err
	}
	if err := replacement.save(data); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "Changed password for %s.\n", profile)
	return nil
}

func credentialPaths(dir, provider string) (string, string) {
	name := "token"
	switch provider {
	case "codex":
		name = "auth.json"
	case "opencode":
		return filepath.Join(dir, openCodeDatabaseDir), filepath.Join(dir, "opencode.db.enc")
	case "agy":
		return filepath.Join(dir, "home", agyCredentialFile), filepath.Join(dir, "antigravity-oauth-token.enc")
	}
	path := filepath.Join(dir, name)
	return path, path + ".enc"
}
