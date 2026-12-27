package operator

import (
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// Signins supplies the navigation count, the dashboard's sign-in sentence and
// sign-in targets.
func (s *Service) Signins() ([]store.SigninGroup, error) { return s.store.Signins() }

// SigninDetails adds the credential verdict to the matching primary account.
// A group can contain both local and provider failures on different devices.
func (s *Service) SigninDetails() ([]store.SigninGroup, error) {
	groups, err := s.Signins()
	if err != nil {
		return nil, err
	}
	at := s.store.Now()
	byMachine := make(map[string]map[string]string)
	for _, g := range groups {
		for i := range g.Hosts {
			h := &g.Hosts[i]
			if h.Slot != 1 || !store.SigninSupported(h.CLI, h.Slot) || h.CLI == "gh" {
				continue
			}
			if g.SavedSigninIssue != model.CredFailed && (h.NotInstalled || h.Status != "unknown" && h.Status != "failing") {
				continue
			}
			failures, ok := byMachine[h.MachineID]
			if !ok {
				failures, err = s.credentialFailures(h.MachineID, at)
				if err != nil {
					return nil, err
				}
				byMachine[h.MachineID] = failures
			}
			if source, failed := failures[credentialProvider(h.CLI)]; failed {
				if model.InvalidSavedSignin(model.CredFailed, source) {
					h.Status, h.Reason = "saved_signin_invalid", SavedSigninStep
				} else {
					h.Status, h.Reason = "failing", "Last request failed"
				}
			}
		}
	}
	return groups, nil
}

// MachineSignins maps each credential provider on one machine to that
// machine's primary-account row on Sign-ins.
func (s *Service) MachineSignins(machineID string) (map[string]store.SigninHost, error) {
	groups, err := s.SigninDetails()
	if err != nil {
		return nil, err
	}
	hosts := make(map[string]store.SigninHost)
	for _, g := range groups {
		for _, h := range g.Hosts {
			if h.MachineID == machineID && h.Slot == 1 {
				hosts[credentialProvider(h.CLI)] = h
			}
		}
	}
	return hosts, nil
}
