package operator

import "github.com/TED-H-com/AI-Intune/internal/store"

func (s *Service) UsageAlertSettings() (store.UsageAlertSettings, error) {
	return s.store.UsageAlertSettings()
}

func (s *Service) PreviewUsageAlertSettings(values store.UsageAlertValues) (store.UsageAlertSettingsPreview, error) {
	return s.store.PreviewUsageAlertSettings(values)
}

func (s *Service) ApplyUsageAlertSettings(req store.UsageAlertSettingsRequest, key string, actor Actor) (store.UsageAlertSettingsResult, error) {
	return s.store.ApplyUsageAlertSettings(req, key, auditFromActor(actor))
}

// A malformed form has no canonical request and does not consume its key.
func (s *Service) RecordUsageAlertTransportRejection(actor Actor) error {
	entry := auditFromActor(actor)
	entry.Action = store.AuditUsageAlertSettings
	entry.Subject = "usage-alerts"
	entry.Detail = store.OperatorTransportRejectionPrefix + "invalid usage alert settings form"
	return s.store.RecordAudit(entry)
}
