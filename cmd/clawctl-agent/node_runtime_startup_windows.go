//go:build windows

package main

import (
	"errors"
	"fmt"

	"golang.org/x/sys/windows/registry"
)

// runKeys are the registry keys whose values Windows starts when a user
// signs in.
var runKeys = []struct {
	root registry.Key
	name string
	path string
}{
	{registry.CURRENT_USER, `HKCU`, `Software\Microsoft\Windows\CurrentVersion\Run`},
	{registry.CURRENT_USER, `HKCU`, `Software\Microsoft\Windows\CurrentVersion\RunOnce`},
	{registry.LOCAL_MACHINE, `HKLM`, `Software\Microsoft\Windows\CurrentVersion\Run`},
	{registry.LOCAL_MACHINE, `HKLM`, `Software\Microsoft\Windows\CurrentVersion\RunOnce`},
}

// registryRunEntries lists the string values of the Run and RunOnce keys. A
// key that is missing is passed over; a machine-wide key this user cannot
// read is passed over too.
func registryRunEntries() ([]startupEntry, error) {
	var entries []startupEntry
	for _, run := range runKeys {
		where := run.name + `\` + run.path
		key, err := registry.OpenKey(run.root, run.path, registry.QUERY_VALUE)
		if errors.Is(err, registry.ErrNotExist) {
			continue
		}
		if err != nil {
			if run.root == registry.LOCAL_MACHINE {
				continue
			}
			return nil, fmt.Errorf("could not read %s to check for programs on AI-Intune's Node runtime: %w", where, err)
		}
		names, err := key.ReadValueNames(0)
		if err != nil {
			key.Close()
			return nil, fmt.Errorf("could not read %s to check for programs on AI-Intune's Node runtime: %w", where, err)
		}
		for _, name := range names {
			// GetStringValue reads REG_SZ and REG_EXPAND_SZ without
			// expanding %USERPROFILE%; the check matches the folder below it.
			value, _, err := key.GetStringValue(name)
			if err != nil {
				continue
			}
			entries = append(entries, startupEntry{name: name, where: where, command: value})
		}
		key.Close()
	}
	return entries, nil
}
