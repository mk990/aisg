package main

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// Read escape sequences with a timeout so Escape alone cancels immediately.
func (a app) pickerKey() (byte, error) {
	key, err := a.input.ReadByte()
	if err != nil || key != 27 {
		return key, err
	}
	for i := 0; i < 2; i++ {
		if a.input.Buffered() == 0 {
			n, err := unix.Poll([]unix.PollFd{{Fd: int32(a.in.Fd()), Events: unix.POLLIN}}, 100)
			if err != nil {
				return 0, err
			}
			if n == 0 {
				return 0, cancelled
			}
		}
		b, err := a.input.ReadByte()
		if err != nil {
			return 0, err
		}
		if i == 0 && b != '[' && b != 'O' {
			return 0, cancelled
		}
		if i == 1 {
			switch b {
			case 'A':
				return 16, nil
			case 'B':
				return 14, nil
			}
		}
	}
	return 0, nil
}

func (a app) pick(options []string, title, selected string) (answer string, err error) {
	fd := int(a.in.Fd())
	state, err := term.MakeRaw(fd)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, term.Restore(fd, state)) }()
	return a.pickRaw(options, title, selected)
}

func (a app) pickRaw(options []string, title, selected string) (string, error) {
	pos := max(0, slices.Index(options, selected))
	var menu strings.Builder
	fmt.Fprintf(&menu, "\r\n%s\r\n", title)
	for i, name := range options {
		marker := ""
		if name == selected {
			marker = " *"
		}
		fmt.Fprintf(&menu, "  %d. %s%s\r\n", i+1, name, marker)
	}
	menu.WriteString("Up/down or type a name or number. Enter selects. Esc cancels.\r\n")
	if _, err := fmt.Fprint(a.err, menu.String()); err != nil {
		return "", err
	}
	defer fmt.Fprint(a.err, "\r\n")
	typed := ""
	for {
		display := fmt.Sprintf("%d. %s", pos+1, options[pos])
		if typed != "" {
			display = typed
		}
		if _, err := fmt.Fprintf(a.err, "\r\033[2K> %s", display); err != nil {
			return "", err
		}
		key, err := a.pickerKey()
		if err != nil {
			return "", err
		}
		switch key {
		case 3, 4:
			return "", cancelled
		case 16, 14:
			delta := 1
			if key == 16 {
				delta = -1
			}
			pos = (pos + delta + len(options)) % len(options)
			typed = ""
		case 8, 127:
			if typed != "" {
				typed = typed[:len(typed)-1]
			}
		case '\r', '\n':
			if typed == "" {
				return options[pos], nil
			}
			if strings.EqualFold(typed, "q") {
				return "", cancelled
			}
			if slices.Contains(options, typed) {
				return typed, nil
			}
			if i, err := strconv.Atoi(typed); err == nil && i > 0 && i <= len(options) {
				return options[i-1], nil
			}
			fmt.Fprint(a.err, "\r\nUnknown selection. Try again.\r\n")
			typed = ""
		default:
			if key >= 32 && key <= 126 && len(typed) < 48 {
				typed += string(key)
			}
		}
	}
}

func (a app) addFromPicker(provider string) (int, error) {
	if _, err := fmt.Fprint(a.err, "New profile name: "); err != nil {
		return 1, err
	}
	line, err := a.input.ReadString('\n')
	if err != nil {
		return 1, err
	}
	name := strings.TrimSpace(line)
	if name == "" {
		return 1, cancelled
	}
	if !profileName.MatchString(name) {
		return 1, errors.New("invalid profile name: use 1–48 letters, numbers, underscores or hyphens starting with a letter or number")
	}
	return a.run(request{action: action{command: "add", provider: provider, name: name}})
}
