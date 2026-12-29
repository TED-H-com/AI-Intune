// Command join exercises the public bootstrap entirely on guest loopback.
// The proxy records HTTP outcomes, never bodies, cookies or join codes.
package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/processenv"
	"github.com/TED-H-com/AI-Intune/internal/state"
	"github.com/TED-H-com/AI-Intune/internal/totp"
)

type acceptance struct {
	base                                    string
	client                                  *http.Client
	scripts, starts, approvals, enrollments atomic.Int32
}

func main() {
	log.SetFlags(0)
	if len(os.Args) != 2 {
		log.Fatal("usage: accept debian|ubuntu|oraclelinux")
	}
	if err := run(os.Args[1]); err != nil {
		log.Fatal(err)
	}
}

func run(target string) error {
	// The Hub validates an explicit, non-zero port at startup.
	back, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	address := back.Addr().String()
	front, err := net.Listen("tcp", "127.0.0.1:0")
	back.Close()
	if err != nil {
		return err
	}
	defer front.Close()
	jar, _ := cookiejar.New(nil)
	a := &acceptance{
		base:   fmt.Sprintf("https://hub.example.test:%d", front.Addr().(*net.TCPAddr).Port),
		client: &http.Client{Jar: jar, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
	proxy := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: address})
	proxy.ModifyResponse = a.record
	proxy.ErrorLog = log.New(io.Discard, "", 0)
	server := &http.Server{Handler: proxy, ReadHeaderTimeout: 10 * time.Second}
	defer server.Close()
	go func() {
		if err := server.ServeTLS(front, "server.crt", "server.key"); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Print(err)
		}
	}()
	setup := rand.Text()
	hub := processenv.CommandContext(context.Background(), "./clawctl-hub", "--db", "/acceptance/state/clawctl.sqlite")
	hub.Env = append(os.Environ(), "CLAWCTL_AUTH_MODE=local", "CLAWCTL_LISTEN="+address, "CLAWCTL_PUBLIC_URL="+a.base, "CLAWCTL_SETUP_CODE="+setup)
	if err := hub.Start(); err != nil {
		return err
	}
	defer func() { hub.Process.Kill(); hub.Wait() }()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(250 * time.Millisecond) {
		if _, err := a.request("/healthz", nil, 200); err == nil {
			break
		} else if time.Now().After(deadline) {
			return fmt.Errorf("Hub health: %w", err)
		}
	}
	fmt.Println("Hub ready on HTTPS with a private SQLite ledger")
	if err := a.setup(setup); err != nil {
		return err
	}
	fmt.Println("Administrator signed in with MFA")
	if err := a.join(target); err != nil {
		return err
	}
	id, err := a.reporting("")
	if err != nil {
		return err
	}
	fmt.Println("Running the same join command again")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := a.command(ctx, target).Run(); err != nil {
		return fmt.Errorf("repeat join: %w", err)
	}
	if a.scripts.Load() != 2 || a.starts.Load() != 1 || a.approvals.Load() != 1 || a.enrollments.Load() != 1 {
		return errors.New("expected two script downloads and exactly one start, approval redemption and enrollment")
	}
	if _, err := a.reporting(id); err != nil {
		return err
	}
	if target == "debian" && processenv.CommandContext(context.Background(), "dpkg-query", "-W", "sudo").Run() == nil {
		return errors.New("sudo installed during Debian join")
	}
	fmt.Println("Already joined, same machine and no new approval or enrollment")

	fmt.Println("Stopping the fleet applier path and running the join command again")
	if err := systemctl("stop", "clawctl-fleet-apply.path"); err != nil {
		return err
	}
	last, err := a.rejoin(target)
	if err != nil {
		return fmt.Errorf("join with a stopped applier: %w", err)
	}
	if want := "Already joined to " + a.base + ". The fleet applier was started. Check " + a.base + "/readiness"; last != want {
		return fmt.Errorf("join with a stopped applier ended with %q", last)
	}
	if err := systemctl("is-active", "--quiet", "clawctl-fleet-apply.path"); err != nil {
		return err
	}
	fmt.Println("Fleet applier path restarted")

	fmt.Println("Stopping the agent service and running the join command again")
	if err := systemctl("stop", "clawctl-agent.service"); err != nil {
		return err
	}
	last, err = a.rejoin(target)
	if err != nil {
		return fmt.Errorf("join with a stopped service: %w", err)
	}
	if want := "Already joined to " + a.base + ". The agent service was started. Check " + a.base + "/readiness"; last != want {
		return fmt.Errorf("join with a stopped service ended with %q", last)
	}
	if err := systemctl("is-active", "--quiet", "clawctl-agent.service"); err != nil {
		return err
	}
	if _, err := a.reporting(id); err != nil {
		return err
	}
	fmt.Println("Agent service restarted, same machine and no new approval or enrollment")

	fmt.Println("Removing the agent service and running the join command again")
	if err := systemctl("disable", "--now", "clawctl-agent.service"); err != nil {
		return err
	}
	if err := os.Remove("/etc/systemd/system/clawctl-agent.service"); err != nil {
		return err
	}
	if err := systemctl("daemon-reload"); err != nil {
		return err
	}
	last, err = a.rejoin(target)
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		return fmt.Errorf("join without an agent service: %v, want exit status 1", err)
	}
	if want := "Already enrolled to " + a.base + " without an agent service. Retire device " + id + " in that Hub, remove /home/sample-agent/.config/clawctl/agent.json, and run the join command again."; last != want {
		return fmt.Errorf("join without an agent service ended with %q", last)
	}
	if a.scripts.Load() != 5 || a.starts.Load() != 1 || a.approvals.Load() != 1 || a.enrollments.Load() != 1 {
		return errors.New("expected five script downloads and exactly one start, approval redemption and enrollment")
	}
	fmt.Println("No agent service: the join names the recovery and requests no code")
	return nil
}

func systemctl(args ...string) error {
	if out, err := processenv.CommandContext(context.Background(), "systemctl", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("systemctl %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// rejoin runs the console command on an enrolled device and returns the last
// line it printed. Starting a stopped service waits for a fresh check-in.
func (a *acceptance) rejoin(target string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	out, err := a.command(ctx, target).CombinedOutput()
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	return strings.TrimSpace(lines[len(lines)-1]), err
}

func (a *acceptance) record(resp *http.Response) error {
	switch resp.Request.URL.Path {
	case "/join.sh":
		if resp.StatusCode == 200 {
			a.scripts.Add(1)
		}
	case "/v1/join/start":
		a.starts.Add(1)
		fmt.Printf("Hub received join start (HTTP %d)\n", resp.StatusCode)
	case "/v1/join/poll":
		if resp.StatusCode == 200 {
			a.approvals.Add(1)
			fmt.Println("Device redeemed approval (HTTP 200)")
		}
	case "/v1/enrollments":
		a.enrollments.Add(1)
		fmt.Printf("Hub received enrollment (HTTP %d)\n", resp.StatusCode)
	}
	return nil
}

func (a *acceptance) request(path string, form url.Values, want int) ([]byte, error) {
	var resp *http.Response
	var err error
	if form != nil {
		resp, err = a.client.PostForm(a.base+path, form)
	} else {
		resp, err = a.client.Get(a.base + path)
	}
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != want {
		return nil, fmt.Errorf("%s returned HTTP %d, want %d", path, resp.StatusCode, want)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 2<<20))
}

// Follow the same first-admin and authenticator flow as ops/acceptance.
func (a *acceptance) setup(code string) error {
	if _, err := a.request("/setup", url.Values{"username": {"acceptance"}, "password": {rand.Text()}, "setup_code": {code}}, 303); err != nil {
		return err
	}
	page, err := a.request("/account/security?enroll=1", nil, 200)
	if err != nil {
		return err
	}
	found := regexp.MustCompile(`<code>([A-Z2-7]{4}(?: [A-Z2-7]{1,4})+)</code>`).FindSubmatch(page)
	if found == nil {
		return errors.New("missing authenticator enrollment")
	}
	otp, err := totp.Code(strings.ReplaceAll(string(found[1]), " ", ""), time.Now().Unix()/30)
	if err != nil {
		return err
	}
	_, err = a.request("/account/security/totp/confirm", url.Values{"code": {otp}}, 200)
	return err
}

func (a *acceptance) command(ctx context.Context, target string) *exec.Cmd {
	download := "curl -fsSL " + a.base + "/join.sh | "
	cmd := processenv.CommandContext(ctx, "bash", "-o", "pipefail", "-c", download+"bash -s -- --user sample-agent")
	if target == "ubuntu" {
		cmd = processenv.CommandContext(ctx, "runuser", "-u", "sample-agent", "--", "bash", "-o", "pipefail", "-c", download+"sudo bash")
	}
	cmd.Dir = "/"
	return cmd
}

func (a *acceptance) join(target string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 160*time.Second)
	defer cancel()
	fmt.Println("Fetching /join.sh and running the console command")
	done := make(chan error, 1)
	go func() { done <- a.command(ctx, target).Run() }()
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			return fmt.Errorf("join ended before approval (%v, %d start requests)", err, a.starts.Load())
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
		raw, err := a.request("/v1/operator/joins", nil, 200)
		if err != nil {
			return err
		}
		var list operator.JoinRequestsResult
		if err := json.Unmarshal(raw, &list); err != nil {
			return err
		}
		if len(list.Requests) == 0 {
			continue
		}
		row := list.Requests[0]
		if len(list.Requests) != 1 || row.Hostname != "sample-host-1" || row.User != "sample-agent" || row.State != "pending" || row.OS != "linux" {
			return errors.New("unexpected pending device")
		}
		form := url.Values{
			"join_id": {row.Code}, "display_name": {"Sample-Host-1"},
			"preview_digest": {row.Digest}, "idempotency_key": {rand.Text()},
			"decision": {"approve"}, "monitor_only": {"false"},
		}
		if _, err := a.request("/machines/join/decide", form, 303); err != nil {
			return err
		}
		fmt.Println("Administrator approved the pending device")
		if err := <-done; err != nil {
			return fmt.Errorf("join after approval: %w", err)
		}
		return nil
	}
}

func (a *acceptance) reporting(previous string) (string, error) {
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
		raw, err := a.request("/v1/operator/machines", nil, 200)
		if err != nil {
			return "", err
		}
		var list operator.MachineListResult
		if err := json.Unmarshal(raw, &list); err != nil {
			return "", err
		}
		m, err := reportedMachine(list, previous)
		if err != nil {
			return "", err
		}
		if m != nil {
			fmt.Printf("Hub confirmed one enrolled machine, check-in received, reporting=true, state=%s\n", *m.State)
			return m.MachineID, nil
		}
	}
	return "", errors.New("no reporting machine with enrollment and check-in")
}

// Missing observations may still arrive. A duplicate or changed identity
// is already a failure, even if one of the machines is reporting.
func reportedMachine(list operator.MachineListResult, previous string) (*operator.MachineSummary, error) {
	if list.Total != 1 || len(list.Items) != 1 {
		return nil, fmt.Errorf("registry has %d machines, want one", list.Total)
	}
	m := &list.Items[0]
	if m.MachineID == "" || (previous != "" && previous != m.MachineID) || m.DisplayName != "Sample-Host-1" {
		return nil, errors.New("unexpected registry identity")
	}
	if m.EnrolledAt == nil || m.LastCheckinReceivedAt == nil || m.Reporting == nil || !*m.Reporting {
		return nil, nil
	}
	if m.State == nil || (*m.State != state.Online && *m.State != state.Degraded) {
		return nil, nil
	}
	return m, nil
}
