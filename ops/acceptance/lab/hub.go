//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"html"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httputil"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/processenv"
	"github.com/TED-H-com/AI-Intune/internal/state"
	"github.com/TED-H-com/AI-Intune/internal/totp"
)

const reason = "Verify lab policy"
const operatorPath = "/v1/operator/"

func (l *lab) hub() {
	command("./clawctl-hub", "ai-policy", "keygen", "--out", "/acceptance/ai.pem")
	key, err := rsa.GenerateKey(rand.Reader, 3072)
	must(err)
	must(os.WriteFile("disk.pem", pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), 0600))
	must(os.MkdirAll("/etc/clawctl", 0755))
	must(os.WriteFile("/etc/clawctl/disk-manifest-key.json", encode(object{"n": key.N.Text(16), "e": key.E}), 0644))
	l.fact("ai-policy keygen and RSA-3072 disk key ready")

	back, err := net.Listen("tcp", "127.0.0.1:0")
	must(err)
	address := back.Addr().String()
	front, err := net.Listen("tcp", "127.0.0.1:0")
	back.Close()
	must(err)
	l.base = fmt.Sprintf("https://hub.example.test:%d", front.Addr().(*net.TCPAddr).Port)
	jar, err := cookiejar.New(nil)
	must(err)
	l.client = &http.Client{Jar: jar, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	proxy := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: address})
	proxy.ErrorLog = log.New(io.Discard, "", 0)
	server := &http.Server{Handler: proxy, ReadHeaderTimeout: 10 * time.Second, ErrorLog: proxy.ErrorLog}
	l.shutdown = append(l.shutdown, func() { server.Close() })
	go server.ServeTLS(front, "server.crt", "server.key")

	// Stage untrusted process output outside the artifact tree until checked.
	output, err := os.Create("hub-output")
	must(err)
	hub := processenv.CommandContext(context.Background(), "./clawctl-hub",
		"--db", "/acceptance/state/clawctl.sqlite", "--notify-cmd", "/acceptance/notify.sh",
		"--disk-ops-v2-writes", "--disk-manifest-signing-key", "/acceptance/disk.pem")
	hub.Env = append(hub.Env, "CLAWCTL_AUTH_MODE=local", "CLAWCTL_LISTEN="+address,
		"CLAWCTL_PUBLIC_URL="+l.base, "CLAWCTL_SETUP_CODE="+l.setupCode,
		"CLAWCTL_AI_POLICY_SIGNING_KEY=/acceptance/ai.pem")
	hub.Stdout, hub.Stderr = output, output
	must(hub.Start())
	output.Close()
	l.shutdown = append(l.shutdown, func() {
		hub.Process.Kill()
		hub.Wait()
		l.step("secrets", func() { l.export("hub.log", read("hub-output")) })
	})
	require(l.poll("Hub HTTPS health", time.Now().Add(20*time.Second), 250*time.Millisecond, func() (bool, string) {
		resp, err := l.client.Get(l.base + "/healthz")
		if err != nil {
			return false, err.Error()
		}
		resp.Body.Close()
		return resp.StatusCode == 200, resp.Status
	}), "Hub health timeout")
}

func (l *lab) request(path string, form url.Values, body any, want int) []byte {
	method, content := "GET", ""
	var reader io.Reader
	switch {
	case form != nil:
		method, content, reader = "POST", "application/x-www-form-urlencoded", strings.NewReader(form.Encode())
	case body != nil:
		method, content, reader = "POST", "application/json", bytes.NewReader(encode(body))
	}
	req, err := http.NewRequest(method, l.base+path, reader)
	must(err)
	if content != "" {
		req.Header.Set("Content-Type", content)
	}
	if body != nil {
		req.Header.Set("Idempotency-Key", rand.Text())
	}
	resp, err := l.client.Do(req)
	must(err)
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	must(err)
	if resp.StatusCode != want && !(want == 200 && body != nil && resp.StatusCode == 201) {
		var e struct {
			Code  string
			Error struct{ Code string }
		}
		json.Unmarshal(b, &e)
		require(false, "%s %s HTTP %d want %d %s%s", method, path, resp.StatusCode, want, e.Code, e.Error.Code)
	}
	return b
}

func (l *lab) api(path string, in, out any) []byte {
	data := l.request(operatorPath+path, nil, in, 200)
	if out != nil {
		must(json.Unmarshal(data, out))
	}
	return data
}

func (l *lab) cli(tool string, out any) []byte {
	data := command("./clawctl-operator", "--hub-url", l.base, "--token-file", "/acceptance/view", "call", tool, string(encode(object{"machine_id": l.machine})))
	must(json.Unmarshal(data, out))
	return data
}

// One counter for enrollment, login, token issuance and browser step-up.
// All actions run serially. Never log a code, a form body or a cookie.
func (l *lab) otp() string {
	if time.Now().Unix()/30 <= l.lastStep {
		next := time.Unix((l.lastStep+1)*30, 0)
		require(l.poll("unused TOTP step", next.Add(time.Second), 250*time.Millisecond, func() (bool, string) {
			if time.Now().Before(next) {
				return false, "already used"
			}
			return true, "fresh"
		}), "TOTP step timeout")
	}
	l.lastStep = time.Now().Unix() / 30
	code, err := totp.Code(l.secret, l.lastStep)
	must(err)
	return code
}

func (l *lab) login() {
	l.request("/login", url.Values{"username": {"lab-user"}, "password": {l.password}}, nil, 200)
	l.request("/login/mfa", url.Values{"code": {l.otp()}}, nil, 303)
}

func (l *lab) setup() {
	l.hub()
	l.request("/setup", url.Values{"username": {"lab-user"}, "password": {l.password}, "setup_code": {l.setupCode}}, nil, 303)
	page := l.request("/account/security?enroll=1", nil, nil, 200)
	match := regexp.MustCompile(`<code>([A-Z2-7]{4}(?: [A-Z2-7]{1,4})+)</code>`).FindSubmatch(page)
	require(match != nil, "missing authenticator enrollment")
	l.secret = strings.ReplaceAll(string(match[1]), " ", "")
	l.request("/account/security/totp/confirm", url.Values{"code": {l.otp()}}, nil, 200)
	l.fact("administrator enrolled")
	l.startBrowser()
	l.visit("/login?next=/ai-policy", "login")
	l.submit("/login", object{"username": "lab-user", "password": l.password}, "", "second-factor")
	l.submit("/login/mfa", object{"code": l.otp()}, "", "signed-in")
	l.at("/ai-policy")
	l.fact("browser signed in")

	l.login()
	page = l.request("/account/service-tokens/create", url.Values{
		"name": {"lab-dev"}, "scope": {"view"}, "expiry_days": {"30"}, "max_lifetime": {"none"},
		"routes":   {"GET /v1/operator/ai-policy", "GET /v1/operator/usage"},
		"password": {l.password}, "code": {l.otp()},
	}, nil, 200)
	match = regexp.MustCompile(`id="issued-token"[^>]* value="([^"]+)"`).FindSubmatch(page)
	require(match != nil, "view token not issued")
	l.token = html.UnescapeString(string(match[1]))
	must(os.WriteFile("view", []byte(l.token), 0600))
	var roles struct{ Signing struct{ State string } }
	l.api("ai-roles", nil, &roles)
	require(roles.Signing.State == "configured", "signing=%s want configured", roles.Signing.State)
	l.fact("view token for ai-policy and usage, signing=configured")
	l.publishPolicy("setting", "lab", object{"checkin_interval_seconds": 30, "observation_interval_seconds": 60})
}

type preview struct {
	Digest       string `json:"preview_digest"`
	Current      int64  `json:"current_revision"`
	Assignment   int64  `json:"current_assignment_revision"`
	Revision     int    `json:"revision"`
	Operation    string `json:"operation"`
	Precondition string `json:"precondition"`
}

func (l *lab) preview(path string, body object) preview {
	var p preview
	l.api(path+"/preview", body, &p)
	require(p.Digest != "", "%s missing preview digest", path)
	body["preview_digest"] = p.Digest
	return p
}

func (l *lab) publishPolicy(kind, id string, body object) {
	path := kind + "-policies"
	body["policy_id"] = id
	p := l.preview(path, body)
	body["expected_revision"], body["confirm_policy_id"], body["reason"] = p.Current, id, reason
	l.login()
	l.api(path, body, nil)
	l.fact("published %s policy %s", kind, id)
}

func (l *lab) assignPolicy(kind, id string) {
	path := kind + "-assignments"
	body := object{"scope": "machine", "scope_id": l.machine, "policy_id": id, "policy_revision": 1}
	l.preview(path, body)
	body["confirm_scope_id"], body["reason"] = l.machine, reason
	l.login()
	l.api(path, body, nil)
	l.fact("assigned %s policy %s", kind, id)
}

func (l *lab) join() {
	l.login()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := processenv.CommandContext(ctx, "bash", "-o", "pipefail", "-c", "curl -fsSL "+l.base+"/join.sh | bash -s -- --user sample-agent")
	cmd.Dir = "/"
	done := make(chan error, 1)
	go func() { done <- cmd.Run() }()
	var list operator.JoinRequestsResult
	l.wait("pending join", func() (bool, string) {
		select {
		case err := <-done:
			require(false, "installer ended before approval: %v", err)
		default:
		}
		l.api("joins", nil, &list)
		return len(list.Requests) > 0, fmt.Sprintf("%d requests", len(list.Requests))
	})
	r := list.Requests[0]
	require(len(list.Requests) == 1 && r.Hostname == "sample-host-1" && r.User == "sample-agent" && r.State == "pending" && r.OS == "linux", "unexpected pending machine")
	l.request("/machines/join/decide", url.Values{
		"join_id": {r.Code}, "display_name": {"sample-host-1"}, "preview_digest": {r.Digest}, "idempotency_key": {rand.Text()}, "decision": {"approve"}, "monitor_only": {"false"},
	}, nil, 303)
	l.wait("approved installer exit", func() (bool, string) {
		select {
		case err := <-done:
			require(err == nil, "installer after approval: %v", err)
			return true, "exit 0"
		default:
			return false, "running"
		}
	})
	// The installer is the last client that needs the Debian mirror.
	// Keep the guest's loopback Hub available but take its Docker NIC down
	// before running any third-party CLI.
	command("ip", "link", "set", "dev", "eth0", "down")
	l.fact("guest network restricted to loopback")
	l.wait("one reporting machine", func() (bool, string) {
		var list operator.MachineListResult
		l.api("machines", nil, &list)
		require(list.Total == 1 && len(list.Items) == 1, "machine count %d", list.Total)
		m := list.Items[0]
		require(m.MachineID != "" && m.DisplayName == "sample-host-1", "unexpected registry identity")
		if m.EnrolledAt == nil || m.LastCheckinReceivedAt == nil || m.Reporting == nil || !*m.Reporting || m.State == nil {
			return false, "pending"
		}
		l.machine = m.MachineID
		return *m.State == state.Online, fmt.Sprintf("%s state=%s reporting=true", l.machine, *m.State)
	})
	l.assignPolicy("setting", "lab")
	l.wait("agent reported lab settings digest", func() (bool, string) {
		var board operator.SettingBoardResult
		l.api("settings", nil, &board)
		for _, m := range board.Machines {
			if m.MachineID == l.machine {
				return m.PolicyID == "lab" && m.Verdict == "applied" && m.Settings.CheckinIntervalSeconds == 30 && m.Settings.ObservationIntervalSeconds == 60, fmt.Sprintf("%s %s checkin=%ds observation=%ds", m.PolicyID, m.Verdict, m.Settings.CheckinIntervalSeconds, m.Settings.ObservationIntervalSeconds)
			}
		}
		return false, "machine missing"
	})
}
