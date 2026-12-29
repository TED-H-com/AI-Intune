package store

import (
	"testing"
	"time"
)

func (f usageFixture) due(at time.Time, n int) []UsageAlertDelivery {
	f.t.Helper()
	items, err := f.s.DueUsageAlerts(at)
	if err != nil || len(items) != n {
		f.t.Fatalf("due: %d want %d err %v", len(items), n, err)
	}
	for _, item := range items {
		if ok, err := f.s.UsageAlertDeliveryEligible(item, at); err != nil || !ok {
			f.t.Fatalf("ineligible %+v %v", item, err)
		}
	}
	return items
}

func TestUsageAlertDelivery(t *testing.T) {
	f := newUsageFixture(t)
	f.exec(`INSERT INTO ai_usage_alert_episodes(episode_id,machine_id,light,subject,opened_at,value,threshold,evaluated_at)
 VALUES ('1','m1','rate','',?,100,90,?),('2','m1','budget','day',?,10,5,?),('3','m2','rate','',?,30,10,?)`,
		fmtTime(f.now.Add(-time.Minute)), fmtTime(f.now), fmtTime(f.now), fmtTime(f.now), fmtTime(f.now), fmtTime(f.now))
	items := f.due(f.now, 3)
	if items[0].EpisodeID != "1" || items[0].Lane != "raise" {
		t.Fatal(items)
	}
	reserve := func(lane string, at time.Time, want bool) int64 {
		t.Helper()
		seq, err := f.s.ReserveUsageAlertDelivery("m1", "1", lane, at)
		if err != nil || (seq > 0) != want {
			t.Fatal(lane, seq, err)
		}
		return seq
	}
	seq := reserve("raise", f.now, true)
	reserve("raise", f.now.Add(6*time.Hour-time.Second), false)
	if err := f.s.FinishUsageAlertDelivery(seq, false, f.now); err != nil {
		t.Fatal(err)
	}
	f.due(f.now, 3)
	seq = reserve("raise", f.now, true)
	if err := f.s.FinishUsageAlertDelivery(seq, true, f.now); err != nil {
		t.Fatal(err)
	}
	f.due(f.now, 2)
	reserve("raise", f.now.Add(time.Hour), false)
	reserve("raise", f.now.Add(6*time.Hour), true)
	f.exec("UPDATE ai_usage_alert_episodes SET closed_at=?,closed_reason='recovered'", fmtTime(f.now))
	f.exec("UPDATE ai_usage_alert_episodes SET raise_delivered_at=? WHERE light='budget'", fmtTime(f.now))
	recovery := f.due(f.now, 1)[0]
	if recovery.Lane != "recovery" || recovery.EpisodeID != "1" {
		t.Fatal(recovery)
	}
	if ok, err := f.s.UsageAlertDeliveryEligible(items[0], f.now); err != nil || ok {
		t.Fatal(ok, err)
	}
	f.due(f.now.Add(24*time.Hour+time.Second), 0)
	f.exec("UPDATE ai_usage_alert_episodes SET closed_reason='light_off' WHERE episode_id='1'")
	f.due(f.now, 0)
	f.exec("UPDATE ai_usage_alert_episodes SET closed_reason='recovered' WHERE episode_id='1'")
	seq = reserve("recovery", f.now, true)
	if err := f.s.FinishUsageAlertDelivery(seq, true, f.now); err != nil {
		t.Fatal(err)
	}
	f.due(f.now, 0)
	f.count("SELECT count(*) FROM ai_usage_alert_episodes WHERE recovery_delivered_at IS NOT NULL", 1)
	f.count("SELECT count(*) FROM ai_usage_alert_reservations WHERE delivered=1 AND completed=1", 2)
	reserve("raise", f.now.Add(48*time.Hour+time.Second), true)
	f.count("SELECT count(*) FROM ai_usage_alert_reservations", 2)
	f.exec(`WITH RECURSIVE ids(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM ids WHERE i<101)
 INSERT INTO ai_usage_alert_episodes(episode_id,machine_id,light,subject,opened_at,value,threshold,evaluated_at)
 SELECT 'e'||i,'m1','stall','job'||i,printf('%03d',i),10,6,? FROM ids`, fmtTime(f.now))
	items = f.due(f.now, 100)
	if items[0].EpisodeID != "e1" || items[99].EpisodeID != "e100" {
		t.Fatal(items[99])
	}
}

func TestUsageAlertLimits(t *testing.T) {
	f := newUsageFixture(t)
	check := func(machine string, at time.Time, want bool) {
		t.Helper()
		seq, err := f.s.ReserveUsageAlertDelivery(machine, newID(), "raise", at)
		if err != nil || (seq > 0) != want {
			t.Fatalf("%s %d %v", machine, seq, err)
		}
	}
	seed := func(n int) {
		f.exec(`WITH RECURSIVE ids(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM ids WHERE i<?)
 INSERT INTO ai_usage_alert_reservations(machine_id,episode_id,lane,reserved_at,completed)
 SELECT 'm1','e'||i,'raise',?,1 FROM ids`, n, fmtTime(f.now))
	}
	seed(19)
	check("m1", f.now, true)
	check("m1", f.now, false)
	seed(179)
	check("m2", f.now, true)
	check("m2", f.now, false)
	check("m1", f.now.Add(time.Hour), true)
}
