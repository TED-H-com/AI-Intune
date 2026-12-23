package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

const artifactDownloadStallTimeout = 60 * time.Second

var errArtifactDownloadStalled = errors.New("artifact download stalled")

// ⚠ token 只送回 Hub；把 agent bearer 帶到 localhost health 會把控制面
// 憑證交給被升級的程式，這跟單純探活是兩回事。
func (d execDeps) hubGetRequest(ctx context.Context, rawURL string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	if d.token != "" && strings.HasPrefix(rawURL, strings.TrimRight(d.hubURL, "/")+"/") {
		req.Header.Set("Authorization", "Bearer "+agentBearer(d.token))
	}
	return req, nil
}

func artifactHTTPGet(d execDeps) execHTTPGetFunc {
	return func(ctx context.Context, rawURL string) (*http.Response, error) {
		req, err := d.hubGetRequest(ctx, rawURL)
		if err != nil {
			return nil, err
		}
		client := *httpClient
		client.Timeout = 0
		resp, err := client.Do(req)
		return resp, redactProxyError(err)
	}
}

type artifactDownloadReader struct {
	body  io.Reader
	timer *time.Timer
	stall time.Duration
}

func (r *artifactDownloadReader) Read(p []byte) (int, error) {
	n, err := r.body.Read(p)
	if n > 0 {
		r.timer.Reset(r.stall)
	}
	return n, err
}
