package main

import (
	_ "embed"
	"fmt"
)

//go:embed completions/_aisg
var zshCompletion string

func (a app) completeProfiles(provider string) error {
	s, err := locateStore()
	if err != nil {
		return err
	}
	data, err := s.readIndex()
	if err != nil {
		return err
	}
	for _, name := range data.Profiles[provider] {
		if _, err := fmt.Fprintln(a.out, name); err != nil {
			return err
		}
	}
	return nil
}
