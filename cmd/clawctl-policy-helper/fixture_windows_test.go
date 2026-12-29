//go:build windows

package main

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
	"golang.org/x/sys/windows"
)

const agentSID = "S-1-5-32-545"

type windowsFixture struct {
	*fixture
	principal string
	scriptErr error
	lookups   []string
	deletions []string
	sleeps    []time.Duration
}

func newWindowsFixture(t *testing.T) *windowsFixture {
	t.Helper()
	root := t.TempDir()
	// Isolate both known folders from the runner's inherited TEMP permissions.
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;" + safefile.ProcessUserSID() + ")")
	must(t, err)
	acl, _, err := sd.DACL()
	must(t, err)
	must(t, windows.SetNamedSecurityInfo(root, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil))
	for _, name := range []string{"ProgramData", "ProgramFiles"} {
		must(t, os.Mkdir(filepath.Join(root, name), 0o700))
	}

	f := &windowsFixture{fixture: baseFixture(t, root, "windows", agentSID)}
	f.e = &env{
		fs:           safefile.Rooted(root),
		goos:         "windows",
		now:          func() time.Time { return f.now },
		random:       rand.Reader,
		version:      "test.1",
		privileged:   func() bool { return true },
		self:         func() ([]byte, error) { return []byte("fixture executable"), nil },
		sleep:        func(d time.Duration) { f.sleeps = append(f.sleeps, d) },
		canonicalSID: canonicalSID,
		powershell: func(script string) (string, error) {
			f.calls = append(f.calls, script)
			if script == agentPrincipalScript {
				return f.principal, f.scriptErr
			}
			return "", f.scriptErr
		},
		lookupSID: func(account string) (string, error) {
			f.lookups = append(f.lookups, account)
			if account != `DOMAIN\agent` {
				return "", os.ErrNotExist
			}
			return agentSID, nil
		},
		deleteAtReboot: func(path string) error {
			f.deletions = append(f.deletions, path)
			return nil
		},
	}
	return f
}

func (f *windowsFixture) registerScript() string {
	f.t.Helper()
	path, ok := f.e.fs.NativePath(f.layout.Binary)
	same(f.t, ok, true)
	same(f.t, path, f.root+`\ProgramFiles\clawctl\clawctl-policy-helper.exe`)
	script, err := registerTaskScript(helperTaskXML(path))
	must(f.t, err)
	return script
}
