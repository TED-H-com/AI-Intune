//go:build unix || windows

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
)

var (
	errWrite        = errors.New("write_failed")
	errTrigger      = errors.New("trigger_failed")
	errUnsafe       = errors.New("unsafe_permissions")
	errConfig       = errors.New("config_invalid")
	errAgentUser    = errors.New("agent_user_ambiguous")
	errNotInstalled = errors.New("not_installed")
)

type commandOptions struct {
	name    string
	machine *string
	key     *string
	agent   *string
	purge   bool
}

// Distinguish omitted flags (usage) from explicitly empty values (invalid config).
func parseCommand(args []string) (commandOptions, bool) {
	var opts commandOptions
	if len(args) == 0 {
		return opts, false
	}
	opts.name = args[0]
	flags := flag.NewFlagSet(opts.name, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	switch opts.name {
	case "install":
		stringFlag := func(name string, dst **string) {
			flags.Func(name, "", func(value string) error {
				*dst = &value
				return nil
			})
		}
		stringFlag("machine", &opts.machine)
		stringFlag("key", &opts.key)
		stringFlag("agent-user", &opts.agent)
	case "uninstall":
		flags.BoolVar(&opts.purge, "purge", false, "")
	case "disable", "enable", "status", "run":
	default:
		return opts, false
	}
	if flags.Parse(args[1:]) != nil || flags.NArg() != 0 {
		return opts, false
	}
	return opts, opts.name != "install" || (opts.machine != nil && opts.key != nil)
}

func helperMain(args []string, e *env, stdout, stderr io.Writer) int {
	if e.goos != "linux" && e.goos != "darwin" && e.goos != "windows" {
		fmt.Fprintln(stderr, "unsupported_os")
		return 2
	}
	opts, ok := parseCommand(args)
	if !ok {
		fmt.Fprintln(stderr, "usage: clawctl-policy-helper install|disable|enable|uninstall|status|run")
		return 2
	}
	layout, _ := aipolicy.HelperLayout(e.goos)
	if opts.name == "status" {
		return printStatus(e.fs, layout, stdout, stderr)
	}
	if !e.privileged() {
		fmt.Fprintln(stderr, "not_privileged")
		return 2
	}
	switch err := e.execute(layout, opts); err {
	case nil:
		return 0
	case safefile.ErrLockTimeout:
		fmt.Fprintln(stderr, "lock_timeout")
		return 3
	case errUnsafe, errConfig, errAgentUser, errNotInstalled:
		fmt.Fprintln(stderr, err)
		return 2
	case errWrite, errTrigger:
		fmt.Fprintln(stderr, err)
	}
	return 1
}

func (e *env) execute(layout aipolicy.Layout, opts commandOptions) error {
	var cfg aipolicy.HelperConfig
	var dir *safefile.Dir
	if opts.name == "install" {
		pub, err := aipolicy.ParsePublicKey(*opts.key)
		if !aipolicy.ValidMachineID(*opts.machine) || err != nil {
			return errConfig
		}
		cfg = aipolicy.HelperConfig{
			Schema: aipolicy.HelperConfigSchema, MachineID: *opts.machine, KeyID: aipolicy.KeyID(pub),
			PublicKey: aipolicy.FormatPublicKey(pub), Enabled: true,
		}
		if e.goos != "windows" && opts.agent != nil && !aipolicy.Printable(*opts.agent, 256) {
			return errConfig
		}
		dir, err = e.createConfigDir(layout.ConfigDir)
		if err != nil {
			return err
		}
	} else {
		var state safefile.State
		dir, state = e.fs.OpenDir(layout.ConfigDir, safefile.Rule{})
		if state == safefile.Absent {
			if opts.name == "run" || opts.name == "uninstall" {
				return nil
			}
			return errNotInstalled
		}
		if state != safefile.OK {
			return errUnsafe
		}
	}
	defer dir.Close()
	lock, err := dir.Lock(aipolicy.HelperLockName, e.lockWait)
	if err == safefile.ErrLockTimeout {
		if opts.name == "run" {
			return nil
		}
		return err
	}
	if err != nil {
		return errUnsafe
	}
	defer lock.Release()

	switch opts.name {
	case "install":
		if err := e.install(layout, dir, cfg, opts.agent); err != nil {
			return err
		}
	case "disable", "enable":
		cfg, err := readConfig(dir, e.goos)
		if err != nil {
			return err
		}
		cfg.Enabled = opts.name == "enable"
		if err := writeConfig(dir, cfg); err != nil {
			return err
		}
	case "uninstall":
		return e.uninstall(layout, dir, opts.purge)
	}
	r := runner{env: e, layout: layout}
	return r.run(dir)
}
