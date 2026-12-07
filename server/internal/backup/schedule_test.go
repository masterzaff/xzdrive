package backup

import (
	"testing"
	"time"
)

func TestNextAt(t *testing.T) {
	jkt, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Fatal(err)
	}
	at := func(d, hm string) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", d+" "+hm, jkt)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	daily := Settings{Schedule: ScheduleDaily, DailyAt: "03:00", TimeZone: "Asia/Jakarta", EveryHours: 24}
	for _, c := range []struct {
		name        string
		queued, now time.Time
		want        time.Time
	}{
		{"before today's slot, yesterday's done", at("2026-12-06", "03:00"), at("2026-12-07", "02:00"), at("2026-12-07", "03:00")},
		{"slot just passed", at("2026-12-06", "03:00"), at("2026-12-07", "03:01"), at("2026-12-07", "03:00")},
		{"today's done", at("2026-12-07", "03:00"), at("2026-12-07", "10:00"), at("2026-12-08", "03:00")},
		{"made by hand after the slot", at("2026-12-07", "09:00"), at("2026-12-07", "10:00"), at("2026-12-08", "03:00")},
		{"missed two days (server off)", at("2026-12-04", "03:00"), at("2026-12-07", "10:00"), at("2026-12-07", "03:00")},
		{"never", time.Time{}, at("2026-12-07", "10:00"), at("2026-12-07", "03:00")},
	} {
		if got := daily.NextAt(c.queued, c.now); !got.Equal(c.want) {
			t.Errorf("%s: NextAt = %v, want %v", c.name, got, c.want)
		}
	}
	every := Settings{Schedule: ScheduleInterval, EveryHours: 6}
	if got := every.NextAt(at("2026-12-07", "01:00"), at("2026-12-07", "02:00")); !got.Equal(at("2026-12-07", "07:00")) {
		t.Errorf("interval: %v", got)
	}

	for _, bad := range []Settings{
		{Schedule: "weekly", EveryHours: 24, Keep: 1},
		{Schedule: ScheduleDaily, DailyAt: "25:00", EveryHours: 24, Keep: 1},
		{Schedule: ScheduleDaily, DailyAt: "03:00", TimeZone: "Mars/Olympus", EveryHours: 24, Keep: 1},
	} {
		if err := bad.Validate(); err == nil {
			t.Errorf("%+v should be invalid", bad)
		}
	}
	ok := Settings{EveryHours: 24, Keep: 1}
	if err := ok.Validate(); err != nil || ok.Schedule != ScheduleInterval || ok.DailyAt != "03:00" {
		t.Errorf("defaults not filled: %+v %v", ok, err)
	}
}
