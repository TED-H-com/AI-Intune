package operator

import (
	"time"

	"github.com/TED-H-com/AI-Intune/internal/certificates"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// CertificateRead is shared by the HTML and operator API adapters. These fields
// include operator-entered free text and must not be presented as secret-scanned.
func (s *Service) CertificateRead() ([]certificates.Status, error) {
	items, err := s.store.Certificates()
	if err != nil {
		return nil, err
	}
	out := []certificates.Status{}
	for _, m := range items {
		out = append(out, certificates.Evaluate(m, time.Now()))
	}
	certificates.Sort(out)
	return out, nil
}

// CertificateWrite is the one write path for certificate monitors, shared
// by the console and the operator API.
func (s *Service) CertificateWrite(req store.CertificateWriteRequest, actor Actor) (store.CertificateWriteResult, error) {
	req.Audit = auditFromActor(actor)
	return s.store.CertificateWrite(req)
}
