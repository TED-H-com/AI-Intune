//go:build !windows

package main

// registryRunEntries has nothing to read off Windows.
func registryRunEntries() ([]startupEntry, error) { return nil, nil }
