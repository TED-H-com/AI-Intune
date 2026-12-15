//go:build windows

package managedinstall

import "os"

// Removal is not supported on Windows (no package lists it in RemovalOS), so
// Remove never reaches this check there.
func ownedByCurrentUser(os.FileInfo) bool { return false }
