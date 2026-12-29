//go:build !windows

package safefile

// ProcessUserSID returns "" on platforms without Windows SIDs.
func ProcessUserSID() string {
	return ""
}
