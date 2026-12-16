//go:build !windows

package main

// listRunningPrograms has nothing to list off Windows, where deleting a
// running program's file does not fail.
func listRunningPrograms() ([]runningProgram, error) { return nil, nil }

func longPath(path string) string { return path }
