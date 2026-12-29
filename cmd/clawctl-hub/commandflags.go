package main

import (
	"flag"
	"fmt"
	"io"
)

// The command entry point prints returned errors. Only an explicit help
// request should print the usage and defaults here.
func parseCommandFlags(fs *flag.FlagSet, args []string, help io.Writer, usage, valueFlag string) error {
	fs.SetOutput(io.Discard)
	err := fs.Parse(args)
	if err == flag.ErrHelp {
		fs.SetOutput(help)
		fmt.Fprintln(help, usage)
		fs.PrintDefaults()
	} else if err != nil && fs.NArg() == 0 && len(args) > 0 {
		// Validate a missing final argument like an explicitly empty value.
		if last := args[len(args)-1]; last == "--"+valueFlag || last == "-"+valueFlag {
			return fs.Set(valueFlag, "")
		}
	}
	return err
}
