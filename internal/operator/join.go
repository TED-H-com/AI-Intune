package operator

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/tailnet"
)

var ErrJoinRate = errors.New("too many join requests; try again in a minute")
var ErrJoinInput = errors.New("invalid machine details")
var joinHost = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]{0,252}$`)
var joinWindowsUser = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_. -]{0,62}[a-zA-Z0-9_-]$|^[a-zA-Z0-9_]$`)
var joinUser = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.-]{0,63}\$?$`)

type JoinRequestsResult struct {
	Requests []store.JoinRequest `json:"requests"`
}

type JoinStart struct {
	Hostname string `json:"hostname"`
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	User     string `json:"user"`
}
type JoinStarted struct {
	Code        string    `json:"join_code"`
	Secret      string    `json:"device_secret"`
	ExpiresAt   time.Time `json:"expires_at"`
	ExpiresIn   int       `json:"expires_in"`
	PollSeconds int       `json:"poll_seconds"`
}
type JoinTailnet struct {
	AuthKey  string   `json:"auth_key"`
	Tags     []string `json:"tags"`
	Hostname string   `json:"hostname"`
}
type JoinBundle struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
}
type JoinPayload struct {
	MonitorOnly bool         `json:"monitor_only,omitempty"`
	State       string       `json:"state"`
	DisplayName string       `json:"display_name"`
	EnrollToken string       `json:"enroll_token"`
	HubURL      string       `json:"hub_url"`
	Tailscale   *JoinTailnet `json:"tailscale,omitempty"`
	Bundle      JoinBundle   `json:"bundle"`
}
type joinDelivery struct {
	payload JoinPayload
	expires time.Time
}
type joinRate struct {
	at time.Time
	n  int
}
type joinState struct {
	now       func() time.Time
	contactMu sync.Mutex
	contacts  map[string]joinContact
	mu        sync.Mutex
	keys      *tailnet.JoinKeys
	payloads  map[string]joinDelivery
	rates     map[string]joinRate
}
type joinContact struct {
	at, expires time.Time
}

const joinInstallerWindow = 30 * time.Second

func (c joinContact) waiting(now time.Time) bool {
	return now.Before(c.expires) && now.Sub(c.at) <= joinInstallerWindow
}

// Polls and downloads record contact independently of approvals, which can
// hold mu across a network call. Never acquire mu while holding contactMu.
func (j *joinState) recordContact(code string, at, expires time.Time) {
	j.contactMu.Lock()
	defer j.contactMu.Unlock()
	if at.Before(expires) && at.After(j.contacts[code].at) {
		j.contacts[code] = joinContact{at.UTC(), expires}
	}
}

func (j *joinState) contact(code string) joinContact {
	j.contactMu.Lock()
	defer j.contactMu.Unlock()
	return j.contacts[code]
}

func (s *Service) joins() *joinState {
	s.joinOnce.Do(func() {
		s.join = &joinState{now: time.Now, contacts: map[string]joinContact{}, payloads: map[string]joinDelivery{}, rates: map[string]joinRate{}}
	})
	return s.join
}
func (s *Service) ConfigureJoinKeys(keys *tailnet.JoinKeys) {
	j := s.joins()
	j.mu.Lock()
	defer j.mu.Unlock()
	j.keys = keys
}
func (s *Service) JoinKeysConfigured() bool {
	j := s.joins()
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.keys.Configured()
}
func (j *joinState) prune(now time.Time) {
	j.contactMu.Lock()
	for code, c := range j.contacts {
		if !now.Before(c.expires) {
			delete(j.contacts, code)
		}
	}
	j.contactMu.Unlock()
	for k, v := range j.payloads {
		if !now.Before(v.expires) {
			delete(j.payloads, k)
		}
	}
	for k, v := range j.rates {
		if now.Sub(v.at) >= time.Minute {
			delete(j.rates, k)
		}
	}
}
func (s *Service) StartJoin(req JoinStart, ip string) (JoinStarted, error) {
	j := s.joins()
	j.mu.Lock()
	defer j.mu.Unlock()
	now := j.now().UTC()
	j.prune(now)
	rate := j.rates[ip]
	if rate.n >= 5 || len(j.rates) >= 4096 && rate.n == 0 {
		return JoinStarted{}, ErrJoinRate
	}
	if rate.n == 0 {
		rate.at = now
	}
	rate.n++
	j.rates[ip] = rate
	validUser := req.OS == "linux" && joinUser.MatchString(req.User) && req.User != "root"
	if req.OS == "windows" {
		validUser = joinWindowsUser.MatchString(req.User) && !strings.Contains(req.User, "..")
	}
	if !joinHost.MatchString(req.Hostname) || (req.OS != "linux" && req.OS != "windows") || (req.Arch != "amd64" && req.Arch != "arm64") || !validUser {
		return JoinStarted{}, ErrJoinInput
	}
	var secret [32]byte
	var codeBytes [8]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return JoinStarted{}, err
	}
	if _, err := rand.Read(codeBytes[:]); err != nil {
		return JoinStarted{}, err
	}
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	for i := range codeBytes {
		codeBytes[i] = alphabet[int(codeBytes[i])%len(alphabet)]
	}
	code := string(codeBytes[:4]) + "-" + string(codeBytes[4:])
	raw := base64.RawURLEncoding.EncodeToString(secret[:])
	hash := sha256.Sum256([]byte(raw))
	expires := now.Add(15 * time.Minute).Truncate(time.Second)
	err := s.store.StartJoin(store.JoinRequest{Code: code, Hostname: req.Hostname, OS: req.OS, Arch: req.Arch, User: req.User, ClientIP: ip, CreatedAt: now, ExpiresAt: expires}, hash[:])
	if err != nil {
		return JoinStarted{}, err
	}
	j.recordContact(code, now, expires)
	return JoinStarted{Code: code, Secret: raw, ExpiresAt: expires, ExpiresIn: int(expires.Unix() - j.now().Unix()), PollSeconds: 5}, nil
}

// JoinDisplayName capitalises the first character of each dash-separated word,
// preserving all remaining characters (host-b becomes Host-B).
func JoinDisplayName(host string) string {
	parts := strings.Split(host, "-")
	for i, p := range parts {
		r := []rune(p)
		if len(r) > 0 {
			r[0] = unicode.ToUpper(r[0])
			parts[i] = string(r)
		}
	}
	return strings.Join(parts, "-")
}

// WaitingForApprovalCount counts the requests the join page and
// `clawctl-hub joins` count as waiting for approval, without the list's
// housekeeping.
func (s *Service) WaitingForApprovalCount() (int, error) {
	j := s.joins()
	j.mu.Lock()
	defer j.mu.Unlock()
	now := j.now()
	rows, err := s.store.LiveJoins(now)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, row := range rows {
		if c := j.contact(row.Code); !c.at.IsZero() {
			row.LastContactAt = &c.at
			row.InstallerWaiting = c.waiting(now)
		}
		if row.WaitingForApproval() {
			n++
		}
	}
	return n, nil
}

func (s *Service) ListJoins() ([]store.JoinRequest, error) {
	j := s.joins()
	j.mu.Lock()
	defer j.mu.Unlock()
	now := j.now()
	j.prune(now)
	return s.listJoinsLocked(j, now)
}

// listJoinsLocked reads the waiting machines and marks an approval whose
// ticket this Hub no longer holds, for example after a restart, as expired.
// An approval it still holds gives the row its approved name. The caller
// holds j.mu.
func (s *Service) listJoinsLocked(j *joinState, now time.Time) ([]store.JoinRequest, error) {
	rows, err := s.store.ListJoins(now)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		if c := j.contact(rows[i].Code); !c.at.IsZero() {
			rows[i].LastContactAt = &c.at
			rows[i].InstallerWaiting = c.waiting(now)
		}
		if rows[i].State == "approved" {
			delivery, ok := j.payloads[rows[i].Code]
			if ok {
				rows[i].ApprovedName = delivery.payload.DisplayName
				continue
			}
			if err := s.store.TransitionJoin(rows[i].Code, "approved", "approval_expired", nil); err != nil {
				return nil, err
			}
			rows[i].State = "approval_expired"
			rows[i].Digest = store.JoinDigest(rows[i])
		}
	}
	return rows, nil
}

// JoinDecisionRequest approves or rejects one waiting machine. PreviewDigest
// is the preview_digest of the request as the operator read it, and
// IdempotencyKey makes a repeated submit replay the first answer.
type JoinDecisionRequest struct {
	Code           string
	DisplayName    string
	Approve        bool
	MonitorOnly    bool
	PreviewDigest  string
	IdempotencyKey string
	Hub            string
	Bundle         JoinBundle
	Actor          Actor
}

func (s *Service) DecideJoin(ctx context.Context, req JoinDecisionRequest) (store.JoinDecisionResult, error) {
	j := s.joins()
	j.mu.Lock()
	defer j.mu.Unlock()
	now := j.now()
	j.prune(now)
	if _, err := s.listJoinsLocked(j, now); err != nil {
		return store.JoinDecisionResult{}, err
	}
	decision := store.JoinDecision{Code: req.Code, DisplayName: req.DisplayName, Approve: req.Approve, MonitorOnly: req.MonitorOnly,
		InstallerWaiting: j.contact(req.Code).waiting(now),
		PreviewDigest:    req.PreviewDigest, IdempotencyKey: req.IdempotencyKey, Audit: auditFromActor(req.Actor)}
	request, replayed, err := s.store.CheckJoinDecision(ctx, decision, now)
	if err != nil {
		return store.JoinDecisionResult{}, err
	}
	if replayed != nil {
		return *replayed, nil
	}
	if !req.Approve {
		result, err := s.store.CommitJoinDecision(ctx, decision, request.State, "")
		if err == nil {
			delete(j.payloads, req.Code)
		}
		return result, err
	}
	hub, bundle := req.Hub, req.Bundle
	expectedBundle := hub + "/v1/join/bundle/" + request.OS + "-" + request.Arch
	legacyLinuxBundle := request.OS == "linux" && bundle.URL == hub+"/v1/join/bundle/"+request.Arch
	if bundle.SHA256 == "" || (bundle.URL != expectedBundle && !legacyLinuxBundle) {
		return store.JoinDecisionResult{}, errors.New("agent download unavailable")
	}
	preview, err := s.PreviewEnrollToken(EnrollTokenPreviewRequest{MonitorOnly: req.MonitorOnly, DisplayName: req.DisplayName, TTLSeconds: 600})
	if err != nil {
		return store.JoinDecisionResult{}, err
	}
	var ts *JoinTailnet
	if request.OS == "linux" && j.keys.Configured() {
		key, err := j.keys.Mint(ctx, req.Code)
		if err != nil {
			return store.JoinDecisionResult{}, err
		}
		ts = &JoinTailnet{key, []string{j.keys.Tag}, strings.ToLower(request.Hostname)}
	}
	key, err := NewIdempotencyKey("join")
	if err != nil {
		return store.JoinDecisionResult{}, err
	}
	// The ticket and the decision are two writes. A browser that goes away
	// between them must not leave a registration that no decision points at.
	ctx = context.WithoutCancel(ctx)
	ticket, err := s.CreateEnrollToken(EnrollTokenCreateRequest{MonitorOnly: req.MonitorOnly, DisplayName: req.DisplayName, TTLSeconds: 600, PreviewDigest: preview.PreviewDigest, Reason: "Approve waiting machine " + req.Code, IdempotencyKey: key, Actor: req.Actor})
	if err != nil {
		return store.JoinDecisionResult{}, err
	}
	result, err := s.store.CommitJoinDecision(ctx, decision, request.State, ticket.MachineID)
	if err != nil {
		_, _ = s.store.RevokeEnrollToken(ticket.MachineID)
		return store.JoinDecisionResult{}, err
	}
	j.payloads[req.Code] = joinDelivery{JoinPayload{req.MonitorOnly, "approved", ticket.DisplayName, ticket.EnrollmentToken, hub, ts, bundle}, now.Add(10 * time.Minute)}
	return result, nil
}
func (s *Service) PollJoin(secret string) (JoinPayload, int, error) {
	if len(secret) != 43 {
		return JoinPayload{}, 404, nil
	}
	j := s.joins()
	now := j.now()
	hash := sha256.Sum256([]byte(secret))
	req, err := s.store.LookupJoin(hash[:], now)
	if errors.Is(err, store.ErrNotFound) {
		return JoinPayload{}, 404, nil
	}
	if err != nil {
		return JoinPayload{}, 500, err
	}
	j.recordContact(req.Code, now, req.ExpiresAt)
	j.mu.Lock()
	defer j.mu.Unlock()
	now = j.now()
	j.prune(now)
	if !now.Before(req.ExpiresAt) {
		delete(j.payloads, req.Code)
		return JoinPayload{State: "expired"}, 410, nil
	}
	// A decision or another redemption may have completed while we waited.
	req.State, err = s.store.JoinState(req.Code)
	if err != nil {
		return JoinPayload{}, 500, err
	}
	switch req.State {
	case "pending":
		return JoinPayload{State: "pending"}, 202, nil
	case "approved":
		payload, ok := j.payloads[req.Code]
		if !ok {
			if err := s.store.TransitionJoin(req.Code, "approved", "approval_expired", nil); err != nil {
				return JoinPayload{}, 500, err
			}
			return JoinPayload{State: "approval_expired"}, 410, nil
		}
		if err := s.store.TransitionJoin(req.Code, "approved", "redeemed", nil); err != nil {
			return JoinPayload{}, 500, err
		}
		delete(j.payloads, req.Code)
		return payload.payload, 200, nil
	default:
		return JoinPayload{State: req.State}, 410, nil
	}
}

// Bundle access is separate from payload redemption so the first successful
// poll ends download authority. The script fetches while pending and verifies
// the archive against the approved digest before extraction.
func (s *Service) JoinBundleAuthorized(secret, os, arch string) bool {
	if len(secret) != 43 {
		return false
	}
	hash := sha256.Sum256([]byte(secret))
	j := s.joins()
	now := j.now()
	r, err := s.store.LookupJoin(hash[:], now)
	if err != nil || r.OS != os || r.Arch != arch || !now.Before(r.ExpiresAt) || (r.State != "pending" && r.State != "approved") {
		return false
	}
	j.recordContact(r.Code, now, r.ExpiresAt)
	return true
}
