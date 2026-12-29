package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

func cmdJob(argv []string) {
	if len(argv) == 0 || isHelpArg(argv[0]) {
		fmt.Fprintln(os.Stderr, "Usage: clawctl-hub job create|list|show|evidence [flags]\n  Run clawctl-hub job SUBCOMMAND --help to see its options.")
		if len(argv) == 0 {
			os.Exit(2)
		}
		return
	}
	switch argv[0] {
	case "create":
		if err := runJobCreateCommand(context.Background(), argv[1:], os.Stdout, os.Stderr); err != nil && !errors.Is(err, flag.ErrHelp) {
			if _, ok := err.(jobTimeoutError); ok {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			exitOnAmbiguousMachine(err)
			log.Fatal(terminalSafe(err.Error()))
		}
	case "list", "show", "evidence", "diagnostics":
		if err := runJobReadCommand(context.Background(), argv, os.Stdout, os.Stderr); err != nil && !errors.Is(err, flag.ErrHelp) {
			exitOnAmbiguousMachine(err)
			log.Fatal(terminalSafe(err.Error()))
		}
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand: job %s (available: create, list, show, evidence, diagnostics)\n", argv[0])
		os.Exit(2)
	}
}

// resolveMachine 把人打的名字對到名冊上的一台。
// allowRetired=false 用在開單（退場的機器不開單），true 用在看歷史。
func resolveMachine(st *store.Store, name string, allowRetired bool) (store.Machine, error) {
	if name == "" {
		return store.Machine{}, errors.New("must specify --machine (display_name or machine_id)")
	}
	ms, err := st.ListMachines()
	if err != nil {
		return store.Machine{}, err
	}
	m, err := selectMachine(name, ms)
	if err != nil {
		return store.Machine{}, err
	}
	if m.RetiredAt != nil && !allowRetired {
		return store.Machine{}, fmt.Errorf("%s was retired at %s, cannot create job", name, m.RetiredAt.UTC().Format(time.RFC3339))
	}
	return m, nil
}
