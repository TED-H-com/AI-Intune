// Keep the real version, enrollment and verify subcommands. Exit as soon as
// the installed daemon starts, before it can send a check-in.
package main

import "os"

func detachConsole()      {}
func containAgent() error { os.Exit(1); return nil }
