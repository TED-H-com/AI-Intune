//go:build !windows

package main

import "os"

func writePrivateFile(path string, body []byte) error {
	return os.WriteFile(path, body, 0o600)
}
