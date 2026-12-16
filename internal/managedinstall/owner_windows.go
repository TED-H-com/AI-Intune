//go:build windows

package managedinstall

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ownedByCurrentUser says whether path belongs to the account the Agent runs
// as. Windows names a file's owner by SID. A folder the Agent made is owned by
// its user, or, when the Agent runs elevated, by the owner its token gives new
// files (the Administrators group), so either counts.
func ownedByCurrentUser(path string, _ os.FileInfo) bool {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil || sd == nil {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return false
	}
	token := windows.GetCurrentProcessToken()
	if user, err := token.GetTokenUser(); err == nil && owner.Equals(user.User.Sid) {
		return true
	}
	defaultOwner, err := tokenDefaultOwner(token)
	return err == nil && owner.Equals(defaultOwner)
}

// tokenOwner is TOKEN_OWNER: the owner the token gives the files it creates.
type tokenOwner struct {
	Owner *windows.SID
}

func tokenDefaultOwner(token windows.Token) (*windows.SID, error) {
	n := uint32(64)
	for {
		b := make([]byte, n)
		err := windows.GetTokenInformation(token, windows.TokenOwner, &b[0], uint32(len(b)), &n)
		if err == nil {
			owner := (*tokenOwner)(unsafe.Pointer(&b[0])).Owner
			// The SID lives in b; copy it so it outlives the buffer.
			return owner.Copy()
		}
		if err != windows.ERROR_INSUFFICIENT_BUFFER || n <= uint32(len(b)) {
			return nil, err
		}
	}
}
