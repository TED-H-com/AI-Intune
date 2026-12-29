//go:build windows

package main

import (
	"os"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
	"golang.org/x/sys/windows"
)

func newWindowsAIHelperTest(t *testing.T) (*aiPolicyAgent, aiPolicySigner, time.Time, safefile.Rule) {
	t.Helper()
	a, signer, now := newAIHelperTest(t, "windows")
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sid := user.User.Sid.String()
	// Isolate the fixture from any permissions inherited from the runner's TEMP.
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;" + sid + ")")
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{"ProgramData", "ProgramFiles"} {
		path := aiTestPath(a, []string{root})
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
			windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
			t.Fatal(err)
		}
	}
	layout, _ := aipolicy.HelperLayout(a.goos)
	return a, signer, now, safefile.Rule{Home: layout.Inbox, Owner: sid}
}

func TestWindowsAIPolicyInbox(t *testing.T) {
	a, signer, now, rule := newWindowsAIHelperTest(t)
	root, state := a.fs.OpenDir(safefile.Path{"ProgramData"}, safefile.Rule{})
	if state != safefile.OK {
		t.Fatalf("open ProgramData returned %s", state)
	}
	defer root.Close()
	if err := root.MkdirDelegated("clawctl-policy-inbox", rule.Owner); err != nil {
		t.Fatal(err)
	}
	checkAIPolicyInbox(t, a, signer, now, rule)
}

func TestWindowsAIPolicyInboxAbsent(t *testing.T) {
	a, signer, now, _ := newWindowsAIHelperTest(t)
	checkAIPolicyInboxAbsent(t, a, signer, now)
}
