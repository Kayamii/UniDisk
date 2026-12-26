package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestLinkHistoryIsForgotten(t *testing.T) {
	f := newAccessFixture(t)
	ctx := context.Background()
	link := func(token string) *PresignedURL {
		l, err := f.st.CreatePresignedURL(ctx, &PresignedURL{Token: token, FileID: f.plan, CreatedBy: f.alice.UserID})
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	used, revoked := link("used"), link("revoked")
	v := Visit{Visitor: "v", Client: "phone", FileID: f.plan, Name: "plan"}
	for range maxLinkEvents + 5 {
		if ok, err := f.st.CountPresignedDownload(ctx, used.ID, v); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	events, err := f.st.LinkEvents(ctx, used.ID, 2*maxLinkEvents)
	if err != nil || len(events) != maxLinkEvents {
		t.Fatalf("%d events (%v), want the last %d", len(events), err, maxLinkEvents)
	}
	if err := f.st.RevokePresigned(ctx, revoked.ID); err != nil {
		t.Fatal(err)
	}
	check := func(when string, now time.Time, events int, there bool) {
		t.Helper()
		if err := f.st.ForgetLinks(ctx, now); err != nil {
			t.Fatal(err)
		}
		if got, _ := f.st.LinkEvents(ctx, used.ID, 2*maxLinkEvents); len(got) != events {
			t.Errorf("%s: %d events, want %d", when, len(got), events)
		}
		if _, err := f.st.PresignedByID(ctx, revoked.ID); errors.Is(err, ErrNotFound) == there {
			t.Errorf("%s: the revoked link: %v", when, err)
		}
	}
	check("before", time.Now().Add(LinkHistory-time.Hour), maxLinkEvents, true)
	check("after", time.Now().Add(LinkHistory+time.Hour), 0, false)
	if l, err := f.st.PresignedByID(ctx, used.ID); err != nil || l.Downloads != maxLinkEvents+5 {
		t.Errorf("the used link: %+v, %v", l, err)
	}
}
