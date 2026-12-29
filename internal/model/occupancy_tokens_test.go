package model

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestOccupancyTokensJSON(t *testing.T) {
	measured, err := json.Marshal(OccupancyEvidence{TotalTokens: new(0)})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(measured, []byte(`"total_tokens":0`)) {
		t.Errorf("measured zero missing from %s", measured)
	}

	unknown, err := json.Marshal(OccupancyEvidence{})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(unknown, []byte(`"total_tokens"`)) {
		t.Errorf("unknown count should be omitted from %s", unknown)
	}

	// A v0.2.0 agent omitted total_tokens even for a measured zero.
	var legacy OccupancyEvidence
	if err := json.Unmarshal([]byte(`{"source":"cron_run_logs","job_id":"j1","provider":"openai"}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.TotalTokens != nil {
		t.Errorf("omitted total_tokens decoded as %d, want nil", *legacy.TotalTokens)
	}
}
