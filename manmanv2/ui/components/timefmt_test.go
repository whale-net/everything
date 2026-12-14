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
		{time.Minute, "1 min ago"},
		{5*time.Minute + 30*time.Second, "5 min ago"},
		{59*time.Minute + 59*time.Second, "59 min ago"},
		{time.Hour, "1 h ago"},
		{23*time.Hour + 59*time.Minute, "23 h ago"},
		{24 * time.Hour, "1 d ago"},
		{30*24*time.Hour - time.Second, "29 d ago"},
		{-5 * time.Minute, "in 5 min"},
		{-3 * time.Hour, "in 3 h"},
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
		{0, "0 s"},
		{3400 * time.Millisecond, "3 s"},
		{59 * time.Second, "59 s"},
		{time.Minute, "1 min"},
		{2*time.Minute + 59*time.Second, "2 min"},
		{time.Hour, "1 h"},
		{time.Hour + 2*time.Minute + 3400*time.Millisecond, "1 h 2 min"},
		{2*time.Hour + 14*time.Minute, "2 h 14 min"},
		{24 * time.Hour, "1 d"},
		{50*time.Hour + 30*time.Minute, "2 d 2 h"},
		{-90 * time.Second, "1 min"},
	}
	for _, c := range cases {
		if got := HumanDuration(c.d); got != c.want {
			t.Errorf("HumanDuration(%v) = %q, want %q", c.d, got, c.want)
		}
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
		">5 min ago</time>",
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
