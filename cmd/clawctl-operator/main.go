// clawctl-operator is the thin operator CLI and stdio MCP server.
// It calls the Hub JSON API. It does not open the ledger.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operatoragent"
	"github.com/TED-H-com/AI-Intune/internal/operatorclient"
	"github.com/TED-H-com/AI-Intune/internal/operatorendpoint"
)

var version = "dev"

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		if errors.Is(err, errUsage) {
			os.Exit(2)
		}
		os.Exit(1)
	}
}

var errUsage = errors.New("usage")

func run(args []string, in io.Reader, out, errOut io.Writer) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(errOut, usageText)
		return errUsage
	}
	if args[0] == "version" {
		fmt.Fprintln(out, version)
		return nil
	}
	tokenFile, args, err := tokenFileFromArgs(args)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return err
	}
	hubURL, rest, err := hubURLFromArgsMode(args, tokenFile != "")
	if err != nil {
		fmt.Fprintln(errOut, err.Error())
		return err
	}
	if len(rest) == 0 {
		fmt.Fprint(errOut, usageText)
		return errUsage
	}
	var client *operatorclient.Client
	if tokenFile != "" {
		client, err = operatorclient.NewWithTokenFile(hubURL, tokenFile)
	} else {
		client, err = operatorclient.New(hubURL)
	}
	if err != nil {
		fmt.Fprintln(errOut, err.Error())
		return err
	}
	svc := &operatoragent.Service{Hub: client, Version: version}
	switch rest[0] {
	case "token":
		if len(rest) < 2 || rest[1] != "rotate" || tokenFile == "" {
			fmt.Fprintln(errOut, "Usage: clawctl-operator --hub-url https://HUB token rotate --token-file PATH [--min-remaining 14d] [--force]")
			return errUsage
		}
		threshold := 14 * 24 * time.Hour
		force := false
		for i := 2; i < len(rest); i++ {
			switch rest[i] {
			case "--force":
				force = true
			case "--min-remaining":
				if i+1 >= len(rest) {
					return errUsage
				}
				i++
				threshold, err = operatorclient.ParseRotationDuration(rest[i])
				if err != nil {
					fmt.Fprintln(errOut, err)
					return errUsage
				}
			default:
				return errUsage
			}
		}
		rotated, rotateErr := client.RotateTokenFile(context.Background(), tokenFile, threshold, force)
		if rotateErr != nil {
			fmt.Fprintln(errOut, rotateErr)
			return rotateErr
		}
		if rotated {
			fmt.Fprintln(out, "Service token rotated.")
		} else {
			fmt.Fprintln(out, "Service token rotation not due.")
		}
		return nil
	case "mcp":
		if len(rest) != 1 {
			fmt.Fprintln(errOut, "mcp does not take arguments")
			return errUsage
		}
		if tokenFile != "" {
			// Best effort: on failure tools/list stays complete and Hub still enforces.
			if self, selfErr := client.ServiceTokenSelf(context.Background()); selfErr == nil && self.Allowlist != nil {
				svc.Allowlist = self.Allowlist
			}
		}
		if err := operatoragent.Serve(context.Background(), in, out, svc); err != nil {
			fmt.Fprintln(errOut, err.Error())
			return err
		}
		return nil
	case "call":
		if len(rest) != 2 && len(rest) != 3 {
			fmt.Fprintln(errOut, "Usage: clawctl-operator call <tool> [json]")
			return errUsage
		}
		var raw json.RawMessage
		if len(rest) == 3 {
			raw = json.RawMessage(rest[2])
		}
		result, callErr := svc.Call(context.Background(), rest[1], raw)
		if callErr != nil {
			encoded, _ := json.Marshal(callErrorPayload(callErr))
			fmt.Fprintln(errOut, string(encoded))
			return callErr
		}
		encoded, err := json.Marshal(result)
		if err != nil {
			fmt.Fprintln(errOut, err.Error())
			return err
		}
		fmt.Fprintln(out, string(encoded))
		return nil
	case "tools":
		encoded, err := json.Marshal(operatoragent.Tools())
		if err != nil {
			return err
		}
		fmt.Fprintln(out, string(encoded))
		return nil
	default:
		fmt.Fprint(errOut, usageText)
		return errUsage
	}
}

func callErrorPayload(err error) any {
	var call *operatoragent.CallError
	if errors.As(err, &call) {
		return call
	}
	return map[string]string{"code": "hub_error", "message": err.Error()}
}

func hubURLFromArgsMode(args []string, service bool) (string, []string, error) {
	selected := ""
	explicit := false
	i := 0
	for i < len(args) {
		switch {
		case args[i] == "--hub-url":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				return "", nil, errors.New("--hub-url requires a value")
			}
			selected = args[i+1]
			explicit = true
			i += 2
		case strings.HasPrefix(args[i], "--hub-url="):
			selected = strings.TrimPrefix(args[i], "--hub-url=")
			explicit = true
			i++
		default:
			goto done
		}
	}
done:
	if !explicit {
		raw, present := os.LookupEnv("CLAWCTL_HUB_URL")
		if !present || raw == "" || strings.TrimSpace(raw) != raw {
			if present {
				return "", nil, errors.New("CLAWCTL_HUB_URL is set but empty or padded")
			}
			return "", nil, errors.New("set --hub-url or CLAWCTL_HUB_URL to the Hub Tailscale origin")
		}
		selected = raw
	}
	if selected == "" || strings.TrimSpace(selected) != selected {
		return "", nil, errors.New("--hub-url is empty or padded")
	}
	if service {
		base, err := operatorclient.ServiceOrigin(selected)
		return base, args[i:], err
	}
	if strings.HasPrefix(selected, "https://") {
		return "", nil, errors.New("an https:// Hub URL needs a service token. Save a token from Account security > Service tokens in a mode 0600 file, then add --token-file PATH")
	}
	endpoint, err := operatorendpoint.ParseBaseURL(selected)
	if err != nil {
		return "", nil, fmt.Errorf("operator Hub URL: %w", err)
	}
	return endpoint.BaseURL(), args[i:], nil
}

const usageText = `clawctl-operator — call the Hub operator JSON API from a tailnet node

  clawctl-operator [--hub-url http://100.x.y.z:8787] mcp
  clawctl-operator [--hub-url URL] call <tool> [json]
  clawctl-operator --hub-url HTTPS_ORIGIN token rotate --token-file PATH [--min-remaining 14d] [--force]
  clawctl-operator [--hub-url URL] tools
  clawctl-operator version

Identity is the Tailscale node this process runs on. Hub WhoIs the TCP source.
Use --token-file PATH with --hub-url https://hub.example.com for service auth.
The token file must be regular, not a symlink, and mode 0600.
Rotation exits 0 when rotated or not due, 1 on failure, 2 for invalid usage.
CLAWCTL_HUB_URL is the same origin when --hub-url is omitted.
Write tools need preview_digest from a previous preview call.
`

func tokenFileFromArgs(args []string) (string, []string, error) {
	var path string
	var out []string
	for i := 0; i < len(args); i++ {
		if args[i] == "call" || args[i] == "mcp" || args[i] == "tools" {
			out = append(out, args[i:]...)
			break
		}
		if args[i] == "--token-file" {
			if path != "" || i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				return "", nil, errors.New("--token-file requires one path")
			}
			i++
			path = args[i]
			continue
		}
		if strings.HasPrefix(args[i], "--token-file=") {
			if path != "" {
				return "", nil, errors.New("duplicate --token-file")
			}
			path = strings.TrimPrefix(args[i], "--token-file=")
			if path == "" {
				return "", nil, errors.New("--token-file requires a path")
			}
			continue
		}
		out = append(out, args[i])
	}
	return path, out, nil
}
