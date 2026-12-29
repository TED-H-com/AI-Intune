package store

import (
	"database/sql"
	"encoding/json"
	"errors"
)

// The receipt and its audit rows are written together at the same instant.
// Match the actor, action and time before checking the request identity.
const findingReceiptQuery = `SELECT i.response_json FROM operator_idempotency i
 WHERE i.idempotency_key=? AND i.operation=? AND i.outcome='ok'
 AND EXISTS (SELECT 1 FROM audit_log a
 WHERE a.auth_subject=? AND a.action=json_extract(i.response_json,'$.action') AND a.at=i.created_at
 AND a.idempotency_key=i.idempotency_key AND a.request_digest=i.request_digest AND a.outcome='ok')`

// FindingReceiptFor returns nil unless the signed-in operator applied this request.
func (s *Store) FindingReceiptFor(key, actor string) (*FindingReceipt, error) {
	if key == "" || len(key) > 200 || actor == "" {
		return nil, nil
	}
	var raw string
	err := s.rdb.QueryRow(findingReceiptQuery, key, findingOperation, actor).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var receipt FindingReceipt
	if err := json.Unmarshal([]byte(raw), &receipt); err != nil {
		return nil, err
	}
	if receipt.AppliedAt == nil || len(receipt.Items) == 0 || (receipt.Action == AuditFindingReopen) != (receipt.Until == nil) {
		return nil, errors.New("invalid finding receipt")
	}
	return &receipt, nil
}
