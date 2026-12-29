//go:build windows

package main

import (
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"golang.org/x/sys/windows"
)

type agentAccount struct {
	name string
}

func canonicalSID(s string) (string, bool) {
	sid, err := windows.StringToSid(s)
	if err != nil || sid.String() != s {
		return "", false
	}
	return s, true
}

func lookupUserSID(account string) (string, error) {
	sid, _, kind, err := windows.LookupSID("", account)
	if err != nil || kind != windows.SidTypeUser {
		return "", errAgentUser
	}
	return sid.String(), nil
}

func (e *env) lookupAgent(user *string) (agentAccount, error) {
	var name string
	if user != nil {
		name = *user
	} else {
		out, err := e.powershell(agentPrincipalScript)
		if err != nil {
			return agentAccount{}, errAgentUser
		}
		if line, ok := strings.CutSuffix(out, "\r\n"); ok {
			name = line
		} else {
			name = strings.TrimSuffix(out, "\n")
		}
		if name == "" || strings.ContainsAny(name, "\r\n") {
			return agentAccount{}, errAgentUser
		}
	}
	if sid, ok := e.canonicalSID(name); ok {
		return agentAccount{name: sid}, nil
	}
	sid, err := e.lookupSID(name)
	if err != nil {
		return agentAccount{}, errAgentUser
	}
	return agentAccount{name: sid}, nil
}

func (e *env) installInboxPath(layout aipolicy.Layout, agent agentAccount) (string, error) {
	return "/" + strings.Join(layout.Inbox, "/"), nil
}
