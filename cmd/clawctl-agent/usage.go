package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

// The step loop owns the listener, spool and upload schedule. Observations
// read state concurrently and HTTP handlers share only the aggregation maps.
type usageAgent struct {
	addr    string
	listen  func(network, address string) (net.Listener, error)
	wanted  func() bool
	changed <-chan struct{}
	keyPath string
	dir     string
	post    func(context.Context, json.RawMessage) (int, error)
	rand    io.Reader
	now     func() time.Time

	state    atomic.Value // string
	server   *http.Server
	done     chan struct{}
	listenAt time.Time

	metrics usageMetrics
	spool   usageSpool
	retryAt time.Time
	backoff time.Duration
}

func newUsageAgent(cfg config, policy *aiPolicyAgent) *usageAgent {
	endpoint := strings.TrimRight(cfg.HubURL, "/") + "/v1/usage/batches"
	return &usageAgent{
		addr:    aipolicy.UsageReceiverAddr,
		listen:  net.Listen,
		wanted:  policy.usage.Load,
		changed: policy.usageChanged,
		keyPath: filepath.Join(filepath.Dir(configPath()), "usage", "hmac.key"),
		dir:     filepath.Join(filepath.Dir(statePath()), "usage"),
		post: func(ctx context.Context, body json.RawMessage) (int, error) {
			return doJSONStatus(ctx, http.MethodPost, endpoint, cfg.AgentToken, body, nil)
		},
		rand:    rand.Reader,
		now:     time.Now,
		metrics: newUsageMetrics(),
	}
}

func (u *usageAgent) State() string {
	if state, ok := u.state.Load().(string); ok {
		return state
	}
	return model.UsageReceiverOff
}

func (u *usageAgent) run(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	defer u.stopReceiver()
	for {
		u.step(ctx, u.now())
		select {
		case <-ctx.Done():
			return
		case <-u.changed:
		case <-ticker.C:
		}
	}
}

func (u *usageAgent) step(ctx context.Context, now time.Time) {
	u.updateReceiver(now)
	u.closeWindows(now)
	u.upload(ctx, now)
}

func (u *usageAgent) receiverKey() ([]byte, error) {
	key, err := readPrivateRegularFile(u.keyPath, 32)
	if err == nil && len(key) == 32 {
		return key, nil
	}
	key = make([]byte, 32)
	if _, err := io.ReadFull(u.rand, key); err != nil {
		return nil, err
	}
	return key, writePrivateFile(u.keyPath, key)
}

func (u *usageAgent) updateReceiver(now time.Time) {
	if !u.wanted() {
		u.stopReceiver()
		return
	}
	if u.server != nil {
		select {
		case <-u.done:
			// Serve returned without a shutdown. Close remaining connections.
			_ = u.server.Close()
			u.server = nil
			u.unavailable(now)
		default:
		}
		return
	}
	if now.Before(u.listenAt) {
		return
	}
	key, err := u.receiverKey()
	if err != nil {
		u.unavailable(now)
		return
	}
	ln, err := u.listen("tcp", u.addr)
	if err != nil {
		u.unavailable(now)
		return
	}
	server := &http.Server{
		Handler:           u.handler(key),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	done := make(chan struct{})
	u.server, u.done = server, done
	u.state.Store(model.UsageReceiverListening)
	go func() {
		defer close(done)
		_ = server.Serve(ln)
	}()
	log.Printf("AI usage: receiving Claude Code metrics on %s", ln.Addr())
}

func (u *usageAgent) unavailable(now time.Time) {
	u.listenAt = now.Add(5 * time.Minute)
	if u.State() != model.UsageReceiverUnavailable {
		u.state.Store(model.UsageReceiverUnavailable)
		log.Printf("AI usage: cannot listen on %s", u.addr)
	}
}

func (u *usageAgent) stopReceiver() {
	if u.server != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := u.server.Shutdown(ctx); err != nil {
			_ = u.server.Close()
		}
		<-u.done
		u.server, u.done = nil, nil
		log.Print("AI usage: receiver stopped")
	}
	u.listenAt = time.Time{}
	u.state.Store(model.UsageReceiverOff)
}

func (u *usageAgent) handler(key []byte) http.Handler {
	slots := make(chan struct{}, 2)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if r.URL.Path != aipolicy.UsageReceiverPath {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/json" {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
		for _, enc := range r.Header.Values("Content-Encoding") {
			if !strings.EqualFold(enc, "identity") {
				w.WriteHeader(http.StatusUnsupportedMediaType)
				return
			}
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				w.WriteHeader(http.StatusRequestEntityTooLarge)
			} else {
				w.WriteHeader(http.StatusBadRequest)
			}
			return
		}
		if !u.metrics.receive(body, key, u.now()) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "{}")
	})
}
