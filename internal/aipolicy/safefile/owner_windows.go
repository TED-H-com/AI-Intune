//go:build windows

package safefile

import "golang.org/x/sys/windows"

// ProcessUserSID returns the process token user's SID or "" on lookup failure.
func ProcessUserSID() string {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return ""
	}
	return user.User.Sid.String()
}
