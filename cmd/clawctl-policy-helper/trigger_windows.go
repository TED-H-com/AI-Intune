//go:build windows

package main

import (
	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
)

func (e *env) installTrigger(_ *safefile.Dir, layout aipolicy.Layout, _ string) error {
	binary, ok := e.fs.NativePath(layout.Binary)
	if !ok {
		return errTrigger
	}
	script, err := registerTaskScript(helperTaskXML(binary))
	if err != nil {
		return errTrigger
	}
	if _, err := e.powershell(script); err != nil {
		return errTrigger
	}
	return nil
}

func (e *env) removeTrigger() error {
	if _, err := e.powershell(removeTaskScript); err != nil {
		return errTrigger
	}
	return nil
}
