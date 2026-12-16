package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/processenv"
)

// machineResources is the part of the operator machine read that holds the
// Agent's measured memory, load and boot id.
type machineResources struct {
	Identity struct {
		Value *struct {
			BootID struct{ Text string } `json:"boot_id"`
		} `json:"value"`
	} `json:"identity"`
	Resources struct {
		Decoded bool `json:"decoded"`
		Invalid bool `json:"invalid"`
		Value   *struct {
			MemTotalBytes     int64    `json:"mem_total_bytes"`
			MemAvailableBytes int64    `json:"mem_available_bytes"`
			Load1m            *float64 `json:"load_1m"`
			MemMeasured       bool     `json:"mem_measured"`
		} `json:"value"`
	} `json:"resources"`
}

// localFacts is what this machine says about itself, read here the way an
// administrator would check by hand.
type localFacts struct {
	memTotal int64
	bootID   string
}

// checkResources waits until the Hub holds the Agent's resource report, then
// checks it against this machine: memory on every system, and on Linux and
// macOS the 1-minute load, the total memory and the boot id exactly.
func (c *hubClient) checkResources(machineID string, agent *process) (string, error) {
	want, err := readLocalFacts()
	if err != nil {
		return "", err
	}
	deadline := time.Now().Add(onlineLimit)
	last := "no answer"
	for time.Now().Before(deadline) {
		if agent != nil {
			if err := agent.exited(); err != nil {
				return "", err
			}
		}
		resp, data, err := c.do(http.MethodGet, "/v1/operator/machines/"+url.PathEscape(machineID), "", nil, nil)
		switch {
		case err != nil:
			last = err.Error()
		case resp.StatusCode != http.StatusOK:
			last = fmt.Sprintf("HTTP %d", resp.StatusCode)
		default:
			var d machineResources
			if err := json.Unmarshal(data, &d); err != nil {
				return "", fmt.Errorf("decode machine %s: %w", machineID, err)
			}
			if d.Resources.Invalid {
				return "", fmt.Errorf("Hub marked machine %s resources invalid", machineID)
			}
			if d.Resources.Decoded && d.Resources.Value != nil && d.Identity.Value != nil {
				return compareResources(runtime.GOOS, d, want)
			}
			last = "no resource report yet"
		}
		time.Sleep(time.Second)
	}
	return "", fmt.Errorf("Hub held no resource report for machine %s within %s: %s", machineID, onlineLimit, last)
}

func compareResources(goos string, d machineResources, want localFacts) (string, error) {
	r := d.Resources.Value
	if !r.MemMeasured || r.MemTotalBytes <= 0 || r.MemAvailableBytes <= 0 || r.MemAvailableBytes > r.MemTotalBytes {
		return "", fmt.Errorf("memory not measured: total=%d available=%d measured=%t", r.MemTotalBytes, r.MemAvailableBytes, r.MemMeasured)
	}
	summary := fmt.Sprintf("memory=%d of %d bytes available", r.MemAvailableBytes, r.MemTotalBytes)
	if goos == "windows" {
		return summary, nil
	}
	if r.Load1m == nil || *r.Load1m < 0 {
		return "", fmt.Errorf("1-minute load not measured")
	}
	if r.MemTotalBytes != want.memTotal {
		return "", fmt.Errorf("Hub memory total %d, this machine reports %d", r.MemTotalBytes, want.memTotal)
	}
	if got := d.Identity.Value.BootID.Text; got == "" || got != want.bootID {
		return "", fmt.Errorf("Hub boot id %q, this machine reports %q", got, want.bootID)
	}
	return fmt.Sprintf("%s load_1m=%.2f boot_id=%s", summary, *r.Load1m, want.bootID), nil
}

func readLocalFacts() (localFacts, error) {
	switch runtime.GOOS {
	case "linux":
		meminfo, err := os.ReadFile("/proc/meminfo")
		if err != nil {
			return localFacts{}, err
		}
		var total int64
		for _, line := range strings.Split(string(meminfo), "\n") {
			if rest, ok := strings.CutPrefix(line, "MemTotal:"); ok {
				fields := strings.Fields(rest)
				if len(fields) > 0 {
					kb, err := strconv.ParseInt(fields[0], 10, 64)
					if err != nil {
						return localFacts{}, fmt.Errorf("MemTotal %q: %w", rest, err)
					}
					total = kb * 1024
				}
			}
		}
		boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
		if err != nil {
			return localFacts{}, err
		}
		return localFacts{memTotal: total, bootID: strings.TrimSpace(string(boot))}, nil
	case "darwin":
		out, err := processenv.CommandContext(context.Background(), "/usr/sbin/sysctl", "-n", "hw.memsize", "kern.bootsessionuuid").Output()
		if err != nil {
			return localFacts{}, fmt.Errorf("sysctl: %w", err)
		}
		lines := strings.Fields(string(out))
		if len(lines) != 2 {
			return localFacts{}, fmt.Errorf("sysctl printed %q", out)
		}
		total, err := strconv.ParseInt(lines[0], 10, 64)
		if err != nil {
			return localFacts{}, fmt.Errorf("hw.memsize %q: %w", lines[0], err)
		}
		return localFacts{memTotal: total, bootID: strings.ToLower(lines[1])}, nil
	}
	return localFacts{}, nil
}
