package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestEveryListedCommandAnswersHelp runs each command that clawctl-hub --help
// lists with --help, as the top-level help tells a person to. Each one must
// print its usage and exit 0 without touching the database.
func TestEveryListedCommandAnswersHelp(t *testing.T) {
	for _, command := range hubCommands {
		t.Run(command.name, func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "must-not-exist.sqlite")
			rawArgs, err := json.Marshal([]string{command.name, "--help"})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestUnknownCommandProcessHelper$")
			cmd.Env = dispatchHelperEnv(dbPath, string(rawArgs))
			output, runErr := cmd.CombinedOutput()
			text := string(output)
			if runErr != nil {
				t.Fatalf("%s --help: exit err=%v, want exit 0\n%s", command.name, runErr, text)
			}
			if !strings.Contains(strings.ToLower(text), "usage") {
				t.Errorf("%s --help prints no usage:\n%s", command.name, text)
			}
			for _, refusal := range []string{"unknown subcommand", "unknown command", "unrecognized", "flag provided but not defined"} {
				if strings.Contains(strings.ToLower(text), refusal) {
					t.Errorf("%s --help answered %q:\n%s", command.name, refusal, text)
				}
			}
			for _, path := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("%s --help touched database path %s: %v", command.name, path, err)
				}
			}
		})
	}
}
