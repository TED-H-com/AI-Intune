package web

import (
	"context"
	"fmt"
	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	"github.com/TED-H-com/AI-Intune/internal/channels"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"time"
)

// RunSigninNotifications uses the existing channel providers and fixed-text audit.
func (s *Server) RunSigninNotifications(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.deliverSigninNotifications(ctx)
		}
	}
}
func (s *Server) deliverSigninNotifications(ctx context.Context) {
	id, e := s.store.SigninNotificationChannel()
	if e != nil || id == "" {
		return
	}
	configs, e := s.store.Channels()
	if e != nil {
		return
	}
	for _, c := range configs {
		if c.ID != id {
			continue
		}
		items, e := s.store.ClaimSigninNotifications()
		if e != nil {
			return
		}
		p := channels.New(c, s.secretProvider)
		for _, n := range items {
			s.sendSigninNotification(ctx, p, n)
		}
	}
}
func (s *Server) sendSigninNotification(ctx context.Context, p channels.Provider, n store.SigninNotification) {
	sendctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	text := fmt.Sprintf("%s: %s %s needs sign-in. %s/signins",
		signinAlertText(n.DisplayName), signinAlertText(n.CLI), signinAlertText(n.Account), s.hubBase)
	e := p.Send(sendctx, channels.Message{Kind: "signin", Text: text})
	_ = s.store.RecordSigninNotificationResult(n.MachineID, p.Name(), e == nil)
}

// signinAlertTextMaxBytes bounds each device name, CLI name and account in a
// sign-in alert.
const signinAlertTextMaxBytes = 256

// signinAlertText is device-reported text as a sign-in alert shows it: on one
// line, without control or format characters, and bounded.
func signinAlertText(value string) string {
	value, _, _ = boundedtext.Scrub(boundedtext.OneLine(value), signinAlertTextMaxBytes)
	return value
}
