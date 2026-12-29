package operator

import (
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// credentialFailures indexes failed credentials by provider, including those
// whose source is empty. Only recognized file sources may leave the Hub.
func (s *Service) credentialFailures(machine string, at time.Time) (map[string]string, error) {
	facts, err := s.store.Facts(machine, at)
	if err != nil {
		return nil, err
	}
	failures := make(map[string]string)
	for _, c := range facts.Credentials {
		if c.Status == string(model.CredFailed) {
			failures[c.Provider] = c.Source
		}
	}
	return failures, nil
}

func credentialProvider(cli string) string {
	if cli == "agy" {
		return "gemini"
	}
	return cli
}

const (
	SavedSigninStep     = "Replace the saved sign-in with a valid one or remove it. The device reports again at its next check-in."
	SavedSigninAction   = "Saved sign-in invalid. " + SavedSigninStep
	RequestFailedAction = "Last request failed. Sign in again on the device."
)

// HostChecklist adds recovery instructions only to measured, failed checks.
// Keep assignment, freshness, ownership and counts from the checklist.
func (s *Service) HostChecklist(machine string, at time.Time) (store.HostChecklist, error) {
	checklist, err := s.store.HostChecklist(machine, at)
	if err != nil {
		return checklist, err
	}
	var failures map[string]string
	for i, item := range checklist.Items {
		cli, ok := strings.CutPrefix(item.Key, "signin:")
		if !ok || item.Status != "fail" {
			continue
		}
		if failures == nil {
			failures, err = s.credentialFailures(machine, at)
			if err != nil {
				return store.HostChecklist{}, err
			}
		}
		if source, failed := failures[credentialProvider(cli)]; failed {
			action := RequestFailedAction
			if model.InvalidSavedSignin(model.CredFailed, source) {
				action = SavedSigninAction
			}
			checklist.Items[i].NextAction = action
		}
	}
	return checklist, nil
}
