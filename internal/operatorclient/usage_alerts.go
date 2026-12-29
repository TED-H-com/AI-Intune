package operatorclient

import (
	"context"
	"errors"
	"net/http"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

const usageAlertSettingsPath = "/v1/operator/usage-alerts"

func validateUsageSettings(s store.UsageAlertSettings) error {
	if store.InvalidUsageAlertField(s.UsageAlertValues) != "" || s.Revision < 0 {
		return errors.New("operator client: invalid usage alert settings")
	}
	return nil
}

func (c *Client) UsageAlertSettings(ctx context.Context) (store.UsageAlertSettings, error) {
	var out store.UsageAlertSettings
	req, err := c.newOperatorRequest(ctx, http.MethodGet, usageAlertSettingsPath, nil)
	if err != nil {
		return out, err
	}
	r, err := c.doRaw(req)
	if err != nil {
		return out, err
	}
	if r.status != 200 {
		return out, errors.New("operator client: unexpected usage settings status")
	}
	if err = validateSettingReadHeaders(r.header); err != nil {
		return out, err
	}
	if err = decodeStrictJSONDocument(r.body, "usage alert settings", &out); err != nil {
		return out, err
	}
	return out, validateUsageSettings(out)
}

func (c *Client) PreviewUsageAlertSettings(ctx context.Context, values store.UsageAlertValues) (store.UsageAlertSettingsPreview, error) {
	var out store.UsageAlertSettingsPreview
	if field := store.InvalidUsageAlertField(values); field != "" {
		return out, errors.New("operator client: invalid " + field)
	}
	r, err := c.postSettingJSON(ctx, usageAlertSettingsPath+"/preview", "", values)
	if err != nil {
		return out, err
	}
	if r.status != 200 {
		return out, errors.New("operator client: unexpected usage preview status")
	}
	if err = validateSettingReadHeaders(r.header); err != nil {
		return out, err
	}
	if err = decodeStrictJSONDocument(r.body, "usage alert preview", &out); err != nil {
		return out, err
	}
	if !out.Values.Equal(values) || !validSHA256Digest(out.PreviewDigest) {
		return out, errors.New("operator client: invalid usage preview binding")
	}
	return out, validateUsageSettings(out.Current)
}

func (c *Client) ApplyUsageAlertSettings(ctx context.Context, key string, body store.UsageAlertSettingsRequest) (store.UsageAlertSettingsResult, error) {
	var out store.UsageAlertSettingsResult
	if !validSettingIdempotencyKey(key) || body.ExpectedRevision == nil || *body.ExpectedRevision < 0 || !validSHA256Digest(body.PreviewDigest) || store.InvalidUsageAlertField(body.UsageAlertValues) != "" || body.Confirm != "USAGE ALERTS" {
		return out, errors.New("operator client: invalid usage settings apply coordinates")
	}
	r, err := c.postSettingJSON(ctx, usageAlertSettingsPath, key, body)
	if err != nil {
		return out, err
	}
	replayed, err := validateSettingWriteHeaders(r)
	if err != nil {
		return out, err
	}
	if r.status != 200 {
		return out, errors.New("operator client: unexpected usage apply status")
	}
	if err = decodeStrictJSONDocument(r.body, "usage alert apply", &out); err != nil {
		return out, err
	}
	expected := *body.ExpectedRevision
	if !out.Settings.UsageAlertValues.Equal(body.UsageAlertValues) || out.Replayed != replayed || (out.Settings.Revision != expected && out.Settings.Revision != expected+1) {
		return out, errors.New("operator client: usage apply result mismatch")
	}
	return out, validateUsageSettings(out.Settings)
}
