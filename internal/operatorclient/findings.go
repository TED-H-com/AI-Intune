package operatorclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

const findingsPath = "/v1/operator/findings"

func (c *Client) Findings(ctx context.Context, q operator.FindingQuery) (operator.FindingPage, error) {
	var page operator.FindingPage
	query := url.Values{}
	for name, value := range map[string]string{"machine": q.Machine, "code": q.Code, "status": q.Status, "cursor": q.Cursor} {
		if value != "" {
			query.Set(name, value)
		}
	}
	if q.Limit != 0 {
		query.Set("limit", strconv.Itoa(q.Limit))
	}
	path := findingsPath
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	req, err := c.newOperatorRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return page, err
	}
	resp, err := c.doRaw(req)
	if err != nil {
		return page, err
	}
	if err := validateJSONNoStoreResponse(resp.header); err != nil {
		return page, err
	}
	if err := decodeStrictJSONDocument(resp.body, "findings", &page); err != nil {
		return operator.FindingPage{}, err
	}
	var previous int64
	for _, item := range page.Items {
		if item.ActionsUnavailable && (item.Status == "resolved" || len(item.ActionKinds) != 0) ||
			item.ItemID <= 0 || previous != 0 && item.ItemID >= previous || item.MachineID == "" || item.Code == "" ||
			q.Machine != "" && q.Machine != item.MachineID && q.Machine != item.DisplayName || q.Code != "" && q.Code != item.Code || q.Status != "" && q.Status != item.Status {
			return operator.FindingPage{}, errors.New("invalid findings page")
		}
		previous = item.ItemID
	}
	return page, nil
}

func (c *Client) PreviewFindings(ctx context.Context, r store.FindingRequest) (store.FindingReceipt, error) {
	if r.PreviewDigest != "" {
		return store.FindingReceipt{}, errors.New("omit the digest when previewing findings")
	}
	return c.findingWrite(ctx, r, "")
}

func (c *Client) ApplyFindings(ctx context.Context, r store.FindingRequest, key string) (store.FindingReceipt, error) {
	if key == "" || !validSHA256Digest(r.PreviewDigest) {
		return store.FindingReceipt{}, errors.New("supply the preview digest and idempotency key")
	}
	return c.findingWrite(ctx, r, key)
}

func (c *Client) findingWrite(ctx context.Context, r store.FindingRequest, key string) (store.FindingReceipt, error) {
	var out store.FindingReceipt
	suffix := "/decision-preview"
	action := store.AuditFindingAcknowledge
	if r.Decision == "deferred" {
		action = store.AuditFindingDefer
	}
	if r.Reopen {
		suffix = "/reopen-preview"
		action = store.AuditFindingReopen
	}
	if key != "" {
		suffix = "/decisions"
		if r.Reopen {
			suffix = "/reopens"
		}
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return out, err
	}
	req, err := c.newOperatorRequest(ctx, http.MethodPost, findingsPath+suffix, bytes.NewReader(raw))
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	resp, err := c.doRaw(req)
	if err != nil {
		return out, err
	}
	if err := validateJSONNoStoreResponse(resp.header); err != nil {
		return out, err
	}
	if err := decodeStrictJSONDocument(resp.body, "finding decision", &out); err != nil {
		return store.FindingReceipt{}, err
	}
	replayed, err := responseReplayEvidenceFromHeader(resp.header)
	if err != nil {
		return store.FindingReceipt{}, err
	}
	if out.Action != action || !validSHA256Digest(out.PreviewDigest) || len(out.Items) != len(r.ItemIDs) || len(out.Items) == 0 ||
		(out.Until == nil) != r.Reopen || r.Until != nil && !out.Until.Equal(r.Until.Truncate(time.Second)) ||
		(out.AppliedAt != nil) != (key != "") || key != "" && out.PreviewDigest != r.PreviewDigest || out.Replayed != replayed || key == "" && replayed {
		return store.FindingReceipt{}, errors.New("the finding receipt does not match the request")
	}
	ids := slices.Clone(r.ItemIDs)
	slices.Sort(ids)
	for i, target := range out.Items {
		if ids[i] != target.ItemID || target.MachineID == "" || target.FindingKey == "" {
			return store.FindingReceipt{}, errors.New("the finding targets changed")
		}
	}
	return out, nil
}
