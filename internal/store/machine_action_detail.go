package store

import (
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// MachineActionDetail reads just the registry and the evidence requested by
// the catalogue. Use the same observation cutoff and decoding as Detail.
func (s *Store) MachineActionDetail(machineID string, now time.Time, connect, hints bool) (Detail, error) {
	m, err := s.GetMachine(machineID)
	if err != nil {
		return Detail{}, err
	}
	d := Detail{Machine: m, Now: now.UTC()}
	if hints {
		identities, err := identityHintsFromAt(s.rdb, machineID, m.MachineIDHint, d.Now)
		if err != nil {
			return Detail{}, err
		}
		d.IdentityHints = identities.hints
	}
	if connect {
		if err := s.loadDetailIdentity(&d); err != nil {
			return Detail{}, err
		}
		if err := s.loadDetailBAT(&d); err != nil {
			return Detail{}, err
		}
	}
	return d, nil
}

func (s *Store) loadDetailIdentity(d *Detail) error {
	machineID, now := d.Machine.MachineID, d.Now
	if obs, ok, err := s.latestObservationReceivedBy(machineID, KindIdentity, KindIdentity, now); err != nil {
		return err
	} else if ok {
		d.IdentityObserved = true
		d.IdentityObservedAt = &ObservationClock{MeasuredAt: obs.MeasuredAt, ReceivedAt: obs.ReceivedAt}
		if id, ok := unmarshalInto[model.Identity](obs.Payload); ok {
			d.IdentityDecoded = true
			d.Identity = &id
		}
	}
	return nil
}

func (s *Store) loadDetailBAT(d *Detail) error {
	machineID, now := d.Machine.MachineID, d.Now
	if obs, ok, err := s.latestObservationReceivedBy(machineID, KindBAT, KindBAT, now); err != nil {
		return err
	} else if ok {
		d.Connect.Observed = true
		d.Connect.MeasuredAt = obs.MeasuredAt
		d.Connect.ReceivedAt = obs.ReceivedAt
		if b, ok := unmarshalInto[model.BAT](obs.Payload); ok {
			d.Connect = connectInfo(*d, &b)
			d.Connect.Observed = true
			d.Connect.Decoded = true
			d.Connect.MeasuredAt = obs.MeasuredAt
			d.Connect.ReceivedAt = obs.ReceivedAt
		} else {
			d.Connect.Why = "The bat-server observation could not be decoded."
		}
	} else {
		d.Connect = connectInfo(*d, nil)
	}
	return nil
}
