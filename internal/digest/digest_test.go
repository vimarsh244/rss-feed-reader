package digest

import (
	"testing"
	"time"

	"github.com/vimarsh244/rss-feed-reader/internal/store"
)

func TestLastScheduled(t *testing.T) {
	u := &store.User{DigestFrequency: "daily", DigestHour: 7, Timezone: "UTC"}
	now := time.Date(2026, 11, 30, 6, 0, 0, 0, time.UTC)
	if got := LastScheduled(u, now); !got.Equal(time.Date(2026, 11, 29, 7, 0, 0, 0, time.UTC)) {
		t.Errorf("daily before hour: %v", got)
	}
	now = time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)
	if got := LastScheduled(u, now); !got.Equal(time.Date(2026, 11, 30, 7, 0, 0, 0, time.UTC)) {
		t.Errorf("daily after hour: %v", got)
	}
	u.DigestFrequency, u.DigestWeekday = "weekly", 1   // Monday
	now = time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC) // Thursday
	if got := LastScheduled(u, now); !got.Equal(time.Date(2026, 11, 30, 7, 0, 0, 0, time.UTC)) {
		t.Errorf("weekly: %v", got)
	}
}
