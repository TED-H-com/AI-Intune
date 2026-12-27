package web

import (
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

func TestMachineOOMKills(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "Example")
	now := time.Now().UTC()
	body := get(t, s, "/machines/"+id)
	if !strings.Contains(body, "<p>No recent OOM kills reported.</p>") || strings.Contains(body, "Review service memory limits") {
		t.Fatal("the empty state states only that no OOM kills were reported")
	}
	b := model.ObservationBatch{MeasuredAt: now, OOMKills: []model.OOMKill{{Time: now.Add(-time.Minute), Source: "kernel", Unit: "example.service", Process: "worker"}}}
	if err := st.RecordObservation(id, b, now); err != nil {
		t.Fatal(err)
	}
	body = get(t, s, "/machines/"+id)
	for _, want := range []string{"Recent OOM kills", "example.service", "worker", "kernel", "Unavailable",
		"<p>Review service memory limits and workload demand before restarting affected services.</p>"} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %s", want)
		}
	}
	if !showsEnglish(t, get(t, s, "/machines?machines=attention"), "attention.memory") {
		t.Fatal("missing fleet attention")
	}
}
