package operator

import "github.com/TED-H-com/AI-Intune/internal/store"

func (s *Service) AIRoles() (store.AIRoleList, error) { return s.store.AIRoles() }
func (s *Service) AIRole(role string, revision int64) (store.AIRoleDetail, error) {
	return s.store.AIRole(role, revision)
}
func (s *Service) AIPolicyReport(machine string) (store.AIPolicyReport, error) {
	return s.store.AIPolicyReport(machine)
}
func (s *Service) PreviewAIRole(req store.AIRoleRequest) (store.AIRolePreview, error) {
	return s.store.PreviewAIRole(req)
}
func (s *Service) PreviewAIAssignment(req store.AIAssignmentRequest) (store.AIAssignmentPreview, error) {
	return s.store.PreviewAIAssignment(req)
}

func aiWrite(actor Actor, key string) store.AIWrite {
	return store.AIWrite{Actor: settingActorLabel(actor), Key: key, Audit: auditFromActor(actor)}
}

func (s *Service) PublishAIRole(actor Actor, key string, req store.AIRoleRequest) (store.AIRoleResult, error) {
	result, err := s.store.PublishAIRole(req, aiWrite(actor, key))
	s.recordSettingFallback(actor, store.AuditAIRolePublish, result.Role, "", key, "", result.Audited, result.Replayed, "Role already published.", err)
	return result, err
}

func (s *Service) AssignAIRole(actor Actor, key string, req store.AIAssignmentRequest) (store.AIAssignmentResult, error) {
	result, err := s.store.AssignAIRole(req, aiWrite(actor, key))
	s.recordSettingFallback(actor, store.AuditAIRoleAssign, result.Assignment.ScopeID, "", key, "", result.Audited, result.Replayed, "Role already assigned.", err)
	return result, err
}

func (s *Service) PreviewAIFileRestore(req store.AIFileRestoreRequest) (store.AIFileRestorePlan, error) {
	return s.store.PreviewAIFileRestore(req)
}

func (s *Service) ApplyAIFileRestore(actor Actor, key string, req store.AIFileRestoreRequest) (store.AIFileRestoreResult, error) {
	result, err := s.store.ApplyAIFileRestore(req, aiWrite(actor, key))
	s.recordSettingFallback(actor, store.AuditAIFileRestore, string(req.FileID), req.MachineID, key, "", result.Audited, result.Replayed, "Restore already approved.", err)
	return result, err
}

func (s *Service) AIFileRestores(machine string) (store.AIFileRestoreList, error) {
	rows, err := s.store.AIFileRestores(machine, 20)
	return store.AIFileRestoreList{Restores: rows}, err
}
