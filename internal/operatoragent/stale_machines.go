package operatoragent

import (
	"context"
	"encoding/json"

	"github.com/TED-H-com/AI-Intune/internal/operator"
)

func (s *Service) staleMachinesList(ctx context.Context, raw json.RawMessage) (any, error) {
	var args struct {
		Cursor *string `json:"cursor"`
	}
	if err := decodeArgs(raw, &args); err != nil {
		return nil, err
	}
	cursor := ""
	if args.Cursor != nil {
		if _, err := operator.DecodeStaleMachineCursor(*args.Cursor); err != nil {
			return nil, &CallError{Code: "invalid_arguments", Message: "cursor must be next_cursor from the previous stale_machines_list page"}
		}
		cursor = *args.Cursor
	}
	h, ok := s.Hub.(interface {
		StaleMachineCandidates(context.Context, string) (operator.StaleMachineReview, error)
	})
	if !ok {
		return nil, &CallError{Code: "not_configured", Message: "Registry review client unavailable"}
	}
	result, err := h.StaleMachineCandidates(ctx, cursor)
	return result, hubErr(err)
}
