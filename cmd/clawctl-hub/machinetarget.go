package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorclient"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

const machineTargetHelp = "Device ID or exact device name (up to 256 bytes)"

type ambiguousMachine string

func (e ambiguousMachine) Error() string { return string(e) }

// invalidMachineTarget refuses a device argument before any request.
type invalidMachineTarget string

func (e invalidMachineTarget) Error() string { return string(e) }

const machineTargetNext = " Give the device ID or its exact name. Run clawctl-hub machines list to find the ID."

// machineTargetProblem names what is wrong with a device argument the Hub
// would refuse, or returns nil when the argument can be looked up.
func machineTargetProblem(target string) error {
	trimmed := strings.TrimSpace(target)
	switch {
	case validOperatorChangeQueryText(target, 256):
		return nil
	case trimmed != target && validOperatorChangeQueryText(trimmed, 256):
		return invalidMachineTarget("Device " + terminalSafe(target) + " has leading or trailing spaces." + machineTargetNext)
	case len(target) > 256:
		return invalidMachineTarget("Device IDs and names have at most 256 bytes." + machineTargetNext)
	}
	return invalidMachineTarget("Device IDs and names contain only printable text." + machineTargetNext)
}

// Resolution and target messages already quote their arguments and give the next step.
func exitOnAmbiguousMachine(err error) {
	message := ""
	if m, ok := errors.AsType[ambiguousMachine](err); ok {
		message = string(m)
	} else if m, ok := errors.AsType[invalidMachineTarget](err); ok {
		message = string(m)
	} else {
		return
	}
	fmt.Fprintln(os.Stderr, message)
	os.Exit(1)
}

// A retired registration can share the name of its replacement. Require
// an explicit ID when the operator could be targeting either registration.
func selectMachine(target string, machines []store.Machine) (store.Machine, error) {
	var match store.Machine
	var ids []string
	for _, m := range machines {
		if m.MachineID == target {
			return m, nil
		}
		if m.DisplayName == target {
			match = m
			ids = append(ids, shellMachineID(m.MachineID))
		}
	}
	switch len(ids) {
	case 0:
		return store.Machine{}, fmt.Errorf("Device %s not found. Run clawctl-hub machines list.", terminalSafe(target))
	case 1:
		return match, nil
	}
	sort.Strings(ids)
	return store.Machine{}, ambiguousMachine(fmt.Sprintf("Multiple devices share the name %s. Run the command again with one of these device IDs in place of the name: %s.", shellMachineID(target), strings.Join(ids, ", ")))
}

func enrolledMachineID(target string) bool {
	if len(target) != 32 {
		return false
	}
	_, err := hex.DecodeString(target)
	return err == nil
}

// readMachineTarget uses the command's first read or preview to check an
// enrolled ID without requiring View. A display name can itself look like an
// ID. Only try it as a name after the Hub confirms the ID does not exist.
func readMachineTarget[T any](ctx context.Context, client *operatorclient.Client, target string, read func(context.Context, string) (T, error)) (string, T, error) {
	if enrolledMachineID(target) {
		value, err := read(ctx, target)
		var api *operatorclient.APIError
		if !errors.As(err, &api) || api.Code != store.OperatorCodeMachineNotFound {
			return target, value, err
		}
	}
	id, err := lookupMachineTarget(ctx, client, target)
	if err != nil {
		var zero T
		return "", zero, err
	}
	value, err := read(ctx, id)
	return id, value, err
}

// Replays already bind the device ID in the preview digest. Never try the
// same write against a second registration.
func machineReplayID(ctx context.Context, client *operatorclient.Client, target string) (string, error) {
	if enrolledMachineID(target) {
		return target, nil
	}
	return lookupMachineTarget(ctx, client, target)
}

func lookupMachineTarget(ctx context.Context, client *operatorclient.Client, target string) (string, error) {
	if strings.TrimSpace(target) == "" {
		return "", errors.New("--machine is required")
	}
	// The read and replay shortcuts accept only 32 hex digits. All other
	// targets reach this point before the first request.
	if !enrolledMachineID(target) {
		if err := machineTargetProblem(target); err != nil {
			return "", err
		}
		// Imported IDs also take precedence over a conflicting display name.
		byID, err := client.ListMachines(ctx, operator.MachineListRequest{MachineID: target, Limit: 1})
		if err != nil {
			return "", err
		}
		if len(byID.Items) == 1 {
			return byID.Items[0].MachineID, nil
		}
	}
	request := operator.MachineListRequest{DisplayName: target, Limit: operator.MaxMachineReadLimit}
	var candidates []store.Machine
	for {
		page, err := client.ListMachines(ctx, request)
		if err != nil {
			return "", err
		}
		for _, item := range page.Items {
			candidates = append(candidates, store.Machine{MachineID: item.MachineID, DisplayName: item.DisplayName})
		}
		if page.NextCursor == nil {
			break
		}
		request.Cursor = *page.NextCursor
	}
	machine, err := selectMachine(target, candidates)
	return machine.MachineID, err
}
