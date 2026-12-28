package simsms

import (
	"context"
	"fmt"
	"testing"
	"time"

	"payments/internal/notifications"
)

func TestInboxKeepsNewestFirstPerPhone(t *testing.T) {
	now := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	in := New(10, WithClock(func() time.Time { now = now.Add(time.Second); return now }))
	ctx := context.Background()

	_ = in.SendSMS(ctx, "+2348010000001", "first")
	_ = in.SendSMS(ctx, "+2348010000002", "other phone")
	_ = in.Send(ctx, notifications.Message{Channel: notifications.ChannelSMS, To: "+2348010000001", Body: "second"})

	got := in.Recent("+2348010000001", 10)
	if len(got) != 2 || got[0].Body != "second" || got[1].Body != "first" {
		t.Fatalf("recent = %+v, want [second first]", got)
	}
	if !got[0].At.After(got[1].At) {
		t.Error("timestamps not increasing")
	}
	if n := len(in.Recent("+2348010000003", 10)); n != 0 {
		t.Errorf("unknown phone returned %d messages", n)
	}
	if n := len(in.Recent("+2348010000001", 1)); n != 1 {
		t.Errorf("limit 1 returned %d", n)
	}
}

func TestInboxIsBounded(t *testing.T) {
	in := New(3)
	for i := 0; i < 10; i++ {
		_ = in.SendSMS(context.Background(), "+2348010000001", fmt.Sprint(i))
	}
	got := in.Recent("+2348010000001", 100)
	if len(got) != 3 || got[0].Body != "9" || got[2].Body != "7" {
		t.Fatalf("recent = %+v, want the newest 3", got)
	}
}

func TestInboxRejectsMissingRecipient(t *testing.T) {
	in := New(3)
	if err := in.SendSMS(context.Background(), "", "x"); err == nil {
		t.Error("expected an error for an empty phone")
	}
	if err := in.Send(context.Background(), notifications.Message{Body: "x"}); err == nil {
		t.Error("expected an error for a message without a recipient")
	}
}
