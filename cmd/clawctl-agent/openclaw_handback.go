package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/probe"
)

// Evidence rows a hand-back adds to the removal's own.
const (
	openClawHandBackExecStartRule = "openclaw-handback-execstart"
	openClawHandBackHealthRule    = "openclaw-handback-health"
	// openClawHandBackHealthWait is how long a restarted OpenClaw has to
	// answer on its port. The removal's own timeout covers a hand-back and a
	// put-back, each with this wait.
	openClawHandBackHealthWait = 90 * time.Second
)

// openClawHandBack is what handing OpenClaw back needs besides systemd.
type openClawHandBack struct {
	httpGet execHTTPGetFunc
	sleep   func(context.Context, time.Duration) error
	now     func() time.Time
	// procDir is where a running OpenClaw's command line is read; "" is /proc.
	procDir string
	// healthWait is how long OpenClaw has to answer after a restart; 0 is
	// openClawHandBackHealthWait.
	healthWait time.Duration
}

func defaultOpenClawHandBack(now func() time.Time) openClawHandBack {
	return openClawHandBack{
		httpGet: func(ctx context.Context, rawURL string) (*http.Response, error) {
			// Only 127.0.0.1 is asked, and never with the Agent's credential.
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
			if err != nil {
				return nil, err
			}
			resp, err := httpClient.Do(req)
			return resp, redactProxyError(err)
		},
		sleep: sleepWithContext,
		now:   now,
	}
}

func (hb openClawHandBack) deps() execDeps {
	d := execDeps{httpGet: hb.httpGet, sleep: hb.sleep, now: hb.now}
	if d.sleep == nil {
		d.sleep = sleepWithContext
	}
	if d.now == nil {
		d.now = time.Now
	}
	return d
}

// health waits for OpenClaw to answer on port, for at most healthWait.
func (hb openClawHandBack) health(ctx context.Context, port int) model.JobVerificationRequest {
	wait := hb.healthWait
	if wait <= 0 {
		wait = openClawHandBackHealthWait
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	return hb.deps().health(ctx, port, openClawHandBackHealthRule)
}

// handOpenClawBack gives OpenClaw back to the user's own unit before
// AI-Intune's folder for it is deleted.
//
// It reads how the unit starts OpenClaw without AI-Intune's drop-in, and
// refuses, changing nothing, when that cannot be read for certain or names
// AI-Intune's own folder, or when OpenClaw is running and the command names
// no --port to check it on. Then it deletes the drop-in, reloads systemd and
// checks that the unit no longer starts AI-Intune's copy. A running OpenClaw
// is restarted on the user's own command and must answer on its port; if it
// does not, the drop-in goes back, systemd is reloaded, and AI-Intune's
// release is started again, so the folder stays and the error says what
// happened. An OpenClaw that was not running is not started.
//
// Without the drop-in there is nothing to hand back, unless OpenClaw is still
// running from AI-Intune's folder; then nothing changes and the job is turned
// down.
func handOpenClawBack(ctx context.Context, home, fragment, dropIn string, dropInThere bool,
	systemctl execSystemctlFunc, hb openClawHandBack) ([]model.JobVerificationRequest, error) {
	out, stderr, err := systemctl(ctx, "--user", "show", openClawUnit,
		"-p", "DropInPaths", "-p", "ActiveState", "-p", "MainPID")
	if err != nil {
		return nil, rejectPrecondition("could not ask systemd how " + openClawUnit +
			" starts, so OpenClaw was not removed: " + commandErr(stderr, err))
	}
	own, err := probe.ReadOpenClawOwnStart(home, fragment, strings.Fields(showProperty(out, "DropInPaths")))
	if err != nil {
		return nil, rejectPrecondition(fmt.Sprintf("%s is your own unit (%s), and AI-Intune could not read "+
			"how it starts OpenClaw without AI-Intune's drop-in: %v. OpenClaw was not removed and nothing was changed.",
			openClawUnit, fragment, err))
	}
	state := showProperty(out, "ActiveState")
	active := state == "active" || state == "activating" || state == "reloading"
	clawctlDir := filepath.Join(home, ".local", "share", "clawctl") + string(filepath.Separator)
	d := hb.deps()
	if !dropInThere {
		if active {
			if err := openClawNotRunningFrom(hb.procDir, showProperty(out, "MainPID"), clawctlDir); err != nil {
				return nil, rejectPrecondition(fmt.Sprintf("%s %v. Restart %s, then remove OpenClaw again. "+
					"Nothing was changed.", openClawUnit, err, openClawUnit))
			}
		}
		return []model.JobVerificationRequest{d.verification(openClawHandBackExecStartRule, "read "+fragment,
			"AI-Intune's drop-in was already gone; "+openClawUnit+" starts "+own.ExecStart, "", 0, true)}, nil
	}
	port := 0
	if active {
		var ok bool
		if port, ok = gatewayPort(own.Args); !ok {
			return nil, rejectPrecondition(fmt.Sprintf("OpenClaw is running, and your own start command (%s) "+
				"names no --port, so AI-Intune could not check that your own OpenClaw answers. "+
				"OpenClaw was not removed and nothing was changed.", own.ExecStart))
		}
	}
	saved, err := os.ReadFile(dropIn)
	if err != nil {
		return nil, rejectPrecondition("could not read " + dropIn + ", so OpenClaw was not removed: " + err.Error())
	}
	if err := os.Remove(dropIn); err != nil {
		return nil, rejectPrecondition(fmt.Sprintf("delete %s: %v. OpenClaw was not removed, and nothing was deleted.",
			dropIn, err))
	}
	var rows []model.JobVerificationRequest
	// fail puts the drop-in back. When that works, OpenClaw is as it was
	// before, so the removal is a rejection with the reason; otherwise the
	// device is part way, and the rows say how far it got.
	fail := func(problem string) ([]model.JobVerificationRequest, error) {
		back, restored := putOpenClawDropInBack(ctx, dropIn, saved, active, port, systemctl, hb)
		if restored {
			return nil, rejectPrecondition(fmt.Sprintf("%s; %s. OpenClaw was not removed, and its folder was kept.",
				problem, back))
		}
		return rows, fmt.Errorf("%s; %s. OpenClaw's folder was kept", problem, back)
	}
	if _, stderr, err := systemctl(ctx, "--user", "daemon-reload"); err != nil {
		return fail("daemon-reload: " + commandErr(stderr, err))
	}
	out, stderr, err = systemctl(ctx, "--user", "show", openClawUnit, "-p", "ExecStart")
	if err != nil {
		return fail("could not read " + openClawUnit + "'s ExecStart: " + commandErr(stderr, err))
	}
	execStart := showProperty(out, "ExecStart")
	if execStart == "" || strings.Contains(execStart, clawctlDir) {
		rows = append(rows, d.verification(openClawHandBackExecStartRule,
			"systemctl --user show "+openClawUnit+" -p ExecStart", execStart, "", 1, false))
		return fail("without AI-Intune's drop-in, systemd does not start your own OpenClaw (" + own.ExecStart + ")")
	}
	rows = append(rows, d.verification(openClawHandBackExecStartRule,
		"systemctl --user show "+openClawUnit+" -p ExecStart", execStart, "", 0, true))
	if !active {
		return rows, nil
	}
	if _, stderr, err := systemctl(ctx, "--user", "restart", openClawUnit); err != nil {
		return fail("restart " + openClawUnit + ": " + commandErr(stderr, err))
	}
	health := hb.health(ctx, port)
	rows = append(rows, health)
	if !health.Passed {
		return fail(fmt.Sprintf("your own OpenClaw %s did not answer on port %d", own.Version, port))
	}
	return rows, nil
}

// putOpenClawDropInBack undoes a hand-back that failed, says how far it got,
// and whether OpenClaw is back as it was (its drop-in in place and, if it
// was running, answering on its port again).
func putOpenClawDropInBack(ctx context.Context, dropIn string, saved []byte, active bool, port int,
	systemctl execSystemctlFunc, hb openClawHandBack) (string, bool) {
	if err := atomicWriteFile(dropIn, saved, 0o644); err != nil {
		return "AI-Intune could not put its drop-in back: " + err.Error(), false
	}
	if _, stderr, err := systemctl(ctx, "--user", "daemon-reload"); err != nil {
		return "AI-Intune put its drop-in back, but daemon-reload failed: " + commandErr(stderr, err), false
	}
	if !active {
		return "AI-Intune put its drop-in back", true
	}
	if _, stderr, err := systemctl(ctx, "--user", "restart", openClawUnit); err != nil {
		return "AI-Intune put its drop-in back, but restarting " + openClawUnit + " failed: " + commandErr(stderr, err), false
	}
	if health := hb.health(ctx, port); !health.Passed {
		return fmt.Sprintf("AI-Intune put its drop-in back and restarted %s, but its release did not answer "+
			"on port %d either", openClawUnit, port), false
	}
	return fmt.Sprintf("AI-Intune put its drop-in back, and its release answers on port %d again", port), true
}

// openClawNotRunningFrom says why a running OpenClaw may still be AI-Intune's
// copy: its process cannot be found or read, or its command line names dir.
func openClawNotRunningFrom(procDir, mainPID, dir string) error {
	pid, err := strconv.Atoi(mainPID)
	if err != nil || pid <= 0 {
		return errors.New("is running, and systemd did not say which process runs it, " +
			"so AI-Intune could not tell whether it still runs AI-Intune's copy of OpenClaw")
	}
	if procDir == "" {
		procDir = "/proc"
	}
	cmdline, err := os.ReadFile(filepath.Join(procDir, strconv.Itoa(pid), "cmdline"))
	if err != nil {
		return fmt.Errorf("is running, and AI-Intune could not read what process %d runs (%v)", pid, err)
	}
	if strings.Contains(strings.ReplaceAll(string(cmdline), "\x00", " "), dir) {
		return errors.New("still runs AI-Intune's copy of OpenClaw, though AI-Intune's drop-in is gone")
	}
	return nil
}
