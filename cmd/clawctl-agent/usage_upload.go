package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

func usageRefusalCode(code string) string {
	switch code {
	case "BAD_REQUEST", model.ErrUsageSchemaUnsupported, model.ErrUsageBatchTooLarge,
		model.ErrUsageWindowInvalid, model.ErrUsageDigestConflict:
		return code
	}
	return "unknown"
}

func (u *usageAgent) upload(ctx context.Context, now time.Time) {
	if now.Before(u.retryAt) {
		return
	}
	for range min(10, len(u.spool.files)) {
		if ctx.Err() != nil {
			return
		}
		f := u.spool.files[0]
		path := u.batchPath(f.seq)
		raw, err := readPrivateRegularFile(path, model.UsageBatchMaxBytes)
		if os.IsNotExist(err) {
			u.spool.files = u.spool.files[1:]
			continue
		}
		if err != nil {
			return
		}
		status, err := u.post(ctx, raw)
		var refused *hubHTTPError
		var code string
		if errors.As(err, &refused) {
			status, code = refused.StatusCode, refused.APIError.Code
		} else if err != nil {
			status = 0
		}
		switch {
		case err == nil && (status == http.StatusOK || status == http.StatusCreated):
			u.backoff = 0
		case status == http.StatusBadRequest || status == http.StatusConflict || status == http.StatusRequestEntityTooLarge:
			log.Printf("AI usage: the Hub refused batch %d: HTTP %d %s", f.seq, status, usageRefusalCode(code))
		default:
			u.pauseUploads(now, status)
			return
		}
		if !u.retryAt.IsZero() {
			u.retryAt = time.Time{}
			log.Print("AI usage: uploads resumed")
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return
		}
		u.spool.files = u.spool.files[1:]
	}
}

func (u *usageAgent) pauseUploads(now time.Time, status int) {
	if u.retryAt.IsZero() {
		log.Print("AI usage: uploads paused")
	}
	switch status {
	case http.StatusNotFound:
		u.retryAt = now.Add(time.Hour)
	case http.StatusUnauthorized, http.StatusForbidden:
		u.retryAt = now.Add(10 * time.Minute)
	default:
		u.backoff = min(30*time.Minute, max(time.Minute, 2*u.backoff))
		u.retryAt = now.Add(u.backoff)
	}
}
