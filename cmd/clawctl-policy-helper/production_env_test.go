//go:build unix || windows

package main

import (
	"runtime"
	"testing"
)

func TestProductionEnv(t *testing.T) {
	e := productionEnv()
	same(t, e.goos, runtime.GOOS)
	if e.fs == nil || e.now == nil || e.random == nil || e.privileged == nil || e.self == nil || e.sleep == nil {
		t.Fatal("production environment lacks a shared function")
	}
	if runtime.GOOS == "windows" {
		if e.powershell == nil || e.lookupSID == nil || e.canonicalSID == nil || e.deleteAtReboot == nil {
			t.Fatal("production environment lacks a Windows function")
		}
		return
	}
	if e.command == nil || e.lookup == nil || e.lookupID == nil || e.resolve == nil {
		t.Fatal("production environment lacks a Unix function")
	}
}
