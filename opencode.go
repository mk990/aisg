package main

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

const openCodeDatabaseDir = "database"
const openCodeStagingDir = ".database-staging"
const openCodeDatabase = "opencode.db"
const openCodeExport = "opencode-export\n"

var openCodeFiles = []string{openCodeDatabase, openCodeDatabase + "-wal", openCodeDatabase + "-journal"}

func exportOpenCode() ([]byte, error) {
	out, err := exec.Command("opencode", "auth", "export", "--standalone").Output()
	if err != nil {
		return nil, fmt.Errorf("could not export the local OpenCode login; OpenCode v2 is required: %w", err)
	}
	defer clear(out)
	var accounts []json.RawMessage
	if err := json.Unmarshal(out, &accounts); err != nil {
		return nil, errors.New("OpenCode did not return a valid credentials export")
	}
	if len(accounts) == 0 {
		return nil, errors.New("OpenCode has no saved accounts to import")
	}
	return append([]byte(openCodeExport), bytes.TrimSpace(out)...), nil
}

func (a app) openCode(op action, dir string, guard *os.File) (int, error) {
	live, sealed := credentialPaths(dir, "opencode")
	staging := filepath.Join(dir, openCodeStagingDir)
	raw, err := readFile(sealed, true)
	if err != nil {
		return 1, err
	}
	liveInfo, err := existingDir(live)
	if err != nil {
		return 1, err
	}
	if raw == nil && liveInfo == nil && op.command != "login" {
		return 1, fmt.Errorf("profile needs login: aisg login opencode %s", op.name)
	}
	var executable string
	if op.command != "encrypt" {
		executable, err = exec.LookPath("opencode")
		if err != nil {
			return 1, errors.New("opencode is not installed or not on PATH; run 'aisg doctor'")
		}
		if err := validateOpenCodeArgs(op.args); err != nil {
			return 1, err
		}
	}
	profile := "opencode/" + op.name
	v, saved, err := a.openVault(sealed, profile, raw)
	defer clear(saved)
	if err != nil {
		return 1, err
	}
	if err := os.RemoveAll(staging); err != nil {
		return 1, err
	}
	credentials, imported := bytes.CutPrefix(saved, []byte(openCodeExport))
	if imported && liveInfo != nil {
		// If conversion was interrupted, start again with the original export.
		if err := os.RemoveAll(live); err != nil {
			return 1, err
		}
		liveInfo = nil
	}

	if op.command == "encrypt" {
		if liveInfo != nil {
			if err := sealOpenCode(live, staging, v); err != nil {
				return 1, err
			}
		}
		fmt.Fprintf(a.out, "Encrypted credentials for %s.\n", profile)
		return 0, nil
	}
	if op.command == "launch" && liveInfo == nil && len(saved) == 0 {
		return 1, fmt.Errorf("profile needs login: aisg login opencode %s", op.name)
	}

	config := filepath.Join(dir, "home", ".config", "opencode")
	if err := privateDir(config); err != nil {
		return 1, err
	}
	// The CLI reads this setting before it discovers or starts a server.
	if err := writePrivate(filepath.Join(config, "service.json"), []byte("{\"disabled\":true}\n")); err != nil {
		return 1, err
	}
	if liveInfo == nil {
		if raw == nil {
			if err := v.save(nil); err != nil {
				return 1, err
			}
		}
		var snapshot []byte
		if !imported {
			snapshot = saved
		}
		if err := restoreOpenCode(snapshot, live, staging); err != nil {
			return 1, err
		}
	}
	signals, stop := providerSignals()
	defer stop()
	env := providerEnv("opencode", dir, "")
	if imported {
		cmd := exec.Command(executable, "auth", "import", "--standalone")
		cmd.Env = env
		cmd.Stdin = bytes.NewReader(credentials)
		if err := cmd.Run(); err != nil {
			cleanupErr := os.RemoveAll(live)
			return 1, errors.Join(fmt.Errorf("could not restore the imported OpenCode credentials: %w", err), cleanupErr)
		}
		// Commit the converted import before running the requested command.
		if err := saveOpenCode(live, v); err != nil {
			return 1, err
		}
	}
	args := op.args
	if op.command == "login" {
		args = []string{"auth", "login", "--standalone"}
	} else {
		fmt.Fprintf(a.err, "→ %s\n", profile)
	}
	code, runErr := a.runProvider(executable, args, env, guard, signals)
	if err := sealOpenCode(live, staging, v); err != nil {
		return 1, errors.Join(runErr, err)
	}
	return code, runErr
}

func validateOpenCodeArgs(args []string) error {
	if len(args) > 0 && (args[0] == "service" || args[0] == "attach") {
		return errors.New("OpenCode profiles use a private local server")
	}
	for _, arg := range args {
		if arg == "--server" || strings.HasPrefix(arg, "--server=") {
			return errors.New("OpenCode profiles use a private local server")
		}
	}
	return nil
}

func restoreOpenCode(snapshot []byte, live, staging string) error {
	if err := os.Mkdir(staging, 0700); err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	if len(snapshot) != 0 {
		r := tar.NewReader(bytes.NewReader(snapshot))
		for {
			header, err := r.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return err
			}
			if header.Typeflag != tar.TypeReg || !slices.Contains(openCodeFiles, header.Name) {
				return errors.New("invalid file in encrypted OpenCode database")
			}
			path := filepath.Join(staging, header.Name)
			f, err := openFile(path, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(f, r)
			if err := errors.Join(copyErr, f.Close()); err != nil {
				return err
			}
		}
	}
	return os.Rename(staging, live)
}

func saveOpenCode(live string, v vault) error {
	var snapshot bytes.Buffer
	defer func() { clear(snapshot.Bytes()) }()
	w := tar.NewWriter(&snapshot)
	for i, name := range openCodeFiles {
		data, err := readFile(filepath.Join(live, name), true)
		if err != nil {
			return err
		}
		if data == nil {
			if i == 0 {
				return nil
			}
			continue
		}
		err = w.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: int64(len(data))})
		if err == nil {
			_, err = w.Write(data)
		}
		clear(data)
		if err != nil {
			return err
		}
	}
	if err := w.Close(); err != nil {
		return err
	}
	return v.save(snapshot.Bytes())
}

func sealOpenCode(live, staging string, v vault) error {
	if err := saveOpenCode(live, v); err != nil {
		return fmt.Errorf("could not encrypt the OpenCode database; it was retained for recovery: %w", err)
	}
	if err := os.Rename(live, staging); err != nil {
		return err
	}
	if err := syncDir(filepath.Dir(live)); err != nil {
		return err
	}
	return os.RemoveAll(staging)
}
