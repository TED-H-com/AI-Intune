//go:build windows

package safefile

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	trustedInstallerSID = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"

	fileAddFile         = 0x2
	fileAddSubdirectory = 0x4
	fileDeleteChild     = 0x40
	fileAllAccess       = 0x1F01FF
)

type objectRule struct {
	directory bool
	lock      bool
	delegate  *windows.SID
}

func (r objectRule) delegated(sid *windows.SID) bool {
	return r.delegate != nil && sid.Equals(r.delegate)
}

func (fs *FS) trusted(sid *windows.SID) bool {
	return sid.IsWellKnown(windows.WinLocalSystemSid) ||
		sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) ||
		(fs.user != nil && sid.Equals(fs.user)) ||
		sid.String() == trustedInstallerSID
}

func (fs *FS) allowed(name string, sd *windows.SECURITY_DESCRIPTOR, rule objectRule) bool {
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return false
	}
	if fs.owner != nil {
		owner = fs.owner(name, owner)
	}
	if !fs.trusted(owner) && !rule.delegated(owner) {
		return false
	}
	// Both an absent and a NULL DACL grant full access. An empty ACL
	// grants no access and has zero entries to check.
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		return false
	}
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(dacl, i, &ace) != nil || ace == nil || !fs.allowedACE(ace, rule) {
			return false
		}
	}
	return true
}

func (fs *FS) allowedACE(ace *windows.ACCESS_ALLOWED_ACE, rule objectRule) bool {
	if ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 || ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE {
		return true
	}
	if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
		return false
	}
	mask := fileMask(ace.Mask)
	sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
	if fs.trusted(sid) {
		return true
	}
	// Even a read-only handle can lock the lifecycle file.
	if rule.lock && mask&(windows.FILE_READ_DATA|windows.FILE_WRITE_DATA) != 0 {
		return false
	}
	if rule.delegated(sid) || sid.IsWellKnown(windows.WinCreatorOwnerRightsSid) ||
		sid.IsWellKnown(windows.WinCreatorOwnerSid) || sid.IsWellKnown(windows.WinCreatorGroupSid) {
		return true
	}
	const replace = windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER
	if rule.directory {
		// Creating entries does not grant the right to replace an existing one.
		return mask&(replace|fileDeleteChild) == 0
	}
	const write = windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA | windows.FILE_WRITE_EA | windows.FILE_WRITE_ATTRIBUTES
	return mask&(replace|write) == 0
}

func fileMask(mask windows.ACCESS_MASK) windows.ACCESS_MASK {
	if mask&windows.GENERIC_ALL != 0 {
		mask = mask&^windows.GENERIC_ALL | fileAllAccess
	}
	if mask&windows.GENERIC_WRITE != 0 {
		mask = mask&^windows.GENERIC_WRITE | windows.FILE_GENERIC_WRITE
	}
	if mask&windows.GENERIC_READ != 0 {
		mask = mask&^windows.GENERIC_READ | windows.FILE_GENERIC_READ
	}
	if mask&windows.GENERIC_EXECUTE != 0 {
		mask = mask&^windows.GENERIC_EXECUTE | windows.FILE_GENERIC_EXECUTE
	}
	return mask
}
