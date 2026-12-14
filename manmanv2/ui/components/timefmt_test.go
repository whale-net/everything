package components

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestRelativeTime_Boundaries(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		ago  time.Duration
		want string
	}{
		{0, "just now"},
		{59 * time.Second, "just now"},
		{time.Minute, "1m ago"},
		{5*time.Minute + 30*time.Second, "5m ago"},
		{59*time.Minute + 59*time.Second, "59m ago"},
		{time.Hour, "1h ago"},
		{time.Hour + 14*time.Minute, "1h 14m ago"},
		{23*time.Hour + 59*time.Minute, "23h 59m ago"},
		{24 * time.Hour, "1d ago"},
		{50 * time.Hour, "2d ago"},
		{30*24*time.Hour - time.Second, "29d ago"},
		{-5 * time.Minute, "in 5m"},
		{-3 * time.Hour, "in 3h"},
	}
	for _, c := range cases {
		if got := RelativeTime(now.Add(-c.ago), now); got != c.want {
			t.Errorf("RelativeTime(-%v) = %q, want %q", c.ago, got, c.want)
		}
	}
	if got := RelativeTime(time.Time{}, now); got != "Never" {
		t.Errorf("zero time = %q, want Never", got)
	}
	old := now.Add(-30 * 24 * time.Hour)
	if got, want := RelativeTime(old, now), old.Local().Format("2 Jan 2006"); got != want {
		t.Errorf("30d old = %q, want date %q", got, want)
	}
}

func TestHumanDuration(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{0, "0s"},
		{3400 * time.Millisecond, "3s"},
		{59 * time.Second, "59s"},
		{time.Minute, "1m"},
		{2*time.Minute + 59*time.Second, "2m"},
		{time.Hour, "1h"},
		{time.Hour + 2*time.Minute + 3400*time.Millisecond, "1h 2m"},
		{3*time.Hour + 12*time.Minute, "3h 12m"},
		{24 * time.Hour, "1d"},
		{50*time.Hour + 30*time.Minute, "2d 2h"},
		{-90 * time.Second, "1m"},
	}
	for _, c := range cases {
		if got := HumanDuration(c.d); got != c.want {
			t.Errorf("HumanDuration(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}

func TestDayTime(t *testing.T) {
	now := time.Date(2026, 12, 14, 18, 0, 0, 0, time.Local)
	cases := []struct {
		t    time.Time
		want string
	}{
		{time.Date(2026, 12, 14, 14, 2, 0, 0, time.Local), "Today 14:02"},
		{time.Date(2026, 12, 13, 19, 40, 0, 0, time.Local), "Yesterday 19:40"},
		{time.Date(2026, 12, 3, 8, 12, 0, 0, time.Local), "Dec 3 08:12"},
		{time.Date(2025, 12, 31, 23, 5, 0, 0, time.Local), "Dec 31 2025 23:05"},
		{time.Time{}, ""},
	}
	for _, c := range cases {
		if got := DayTime(c.t, now); got != c.want {
			t.Errorf("DayTime(%v) = %q, want %q", c.t, got, c.want)
		}
	}
	jan1 := time.Date(2027, 1, 1, 9, 0, 0, 0, time.Local)
	if got := DayTime(time.Date(2026, 12, 31, 22, 0, 0, 0, time.Local), jan1); got != "Yesterday 22:00" {
		t.Errorf("yesterday across a year boundary = %q", got)
	}
}

func TestAbsoluteTimeAndUnix(t *testing.T) {
	if AbsoluteTime(time.Time{}) != "" || !UnixTime(0).IsZero() {
		t.Fatal("zero values should stay empty")
	}
	ts := UnixTime(1781524800)
	if got, want := AbsoluteTime(ts), ts.Local().Format(AbsoluteTimeLayout); got != want {
		t.Errorf("AbsoluteTime = %q, want %q", got, want)
	}
}

func TestTimeAgo_Render(t *testing.T) {
	ts := time.Now().Add(-5 * time.Minute)
	var b strings.Builder
	if err := TimeAgo(ts).Render(context.Background(), &b); err != nil {
		t.Fatal(err)
	}
	html := b.String()
	for _, want := range []string{
		`datetime="` + ts.UTC().Format(time.RFC3339) + `"`,
		`title="` + AbsoluteTime(ts) + `"`,
		">5m ago</time>",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("TimeAgo missing %q in %q", want, html)
		}
	}
	b.Reset()
	_ = TimeAgoUnix(0).Render(context.Background(), &b)
	if !strings.Contains(b.String(), ">Never<") {
		t.Errorf("zero TimeAgoUnix = %q", b.String())
	}
}

func TestRelativeTimeShort(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	for ago, want := range map[time.Duration]string{
		30 * time.Second:   "just now",
		12 * time.Minute:   "12m ago",
		3 * time.Hour:      "3h ago",
		3 * 24 * time.Hour: "3d ago",
		-5 * time.Minute:   "in 5m",
	} {
		if got := RelativeTimeShort(now.Add(-ago), now); got != want {
			t.Errorf("RelativeTimeShort(-%v) = %q, want %q", ago, got, want)
		}
	}
	if got := RelativeTimeShort(time.Time{}, now); got != "Never" {
		t.Errorf("zero time = %q, want Never", got)
	}
}
