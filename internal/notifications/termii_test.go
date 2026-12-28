package notifications

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTermiiSenderContract(t *testing.T) {
	var gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"message_id":"1"}`))
	}))
	defer srv.Close()

	sender := NewTermiiSender(TermiiConfig{BaseURL: srv.URL, APIKey: "tk_test", SenderID: "Payments"})
	err := sender.Send(context.Background(), Message{To: "+2348012345678", Body: "Hello"})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if gotPath != "/api/sms/send" {
		t.Errorf("path = %q", gotPath)
	}
	for k, want := range map[string]string{
		"to": "+2348012345678", "from": "Payments", "sms": "Hello",
		"type": "plain", "channel": "generic", "api_key": "tk_test",
	} {
		if gotBody[k] != want {
			t.Errorf("%s = %v, want %q", k, gotBody[k], want)
		}
	}
}

func TestTermiiSenderErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	sender := NewTermiiSender(TermiiConfig{BaseURL: srv.URL, APIKey: "k", SenderID: "s"})

	if err := sender.Send(context.Background(), Message{To: "+234", Body: "x"}); err == nil {
		t.Error("expected an error for a 500 response")
	}
	if err := sender.Send(context.Background(), Message{Body: "x"}); err == nil {
		t.Error("expected an error when the recipient is missing")
	}
}

func TestTermiiSenderDNDChannel(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
	}))
	defer srv.Close()
	sender := NewTermiiSender(TermiiConfig{BaseURL: srv.URL, APIKey: "k", SenderID: "s", Channel: "dnd"})
	if err := sender.Send(context.Background(), Message{To: "+2348012345678", Body: "x"}); err != nil {
		t.Fatalf("send: %v", err)
	}
	if gotBody["channel"] != "dnd" {
		t.Errorf("channel = %v, want dnd", gotBody["channel"])
	}
}
