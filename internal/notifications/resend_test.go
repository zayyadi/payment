package notifications

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestResendSenderContract(t *testing.T) {
	var gotAuth, gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"email_1"}`))
	}))
	defer srv.Close()

	sender := NewResendSender(ResendConfig{BaseURL: srv.URL, APIKey: "re_test", From: "Payments <no-reply@example.com>"})
	err := sender.Send(context.Background(), Message{To: "ada@example.com", Subject: "Hi", Body: "<p>Hello</p>"})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if gotPath != "/emails" || gotAuth != "Bearer re_test" {
		t.Errorf("path=%q auth=%q", gotPath, gotAuth)
	}
	if gotBody["to"].([]any)[0] != "ada@example.com" || gotBody["subject"] != "Hi" || gotBody["html"] != "<p>Hello</p>" {
		t.Errorf("body = %v", gotBody)
	}
}

func TestResendSenderErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
	}))
	defer srv.Close()
	sender := NewResendSender(ResendConfig{BaseURL: srv.URL, APIKey: "k", From: "f"})

	if err := sender.Send(context.Background(), Message{To: "a@b.c", Subject: "s", Body: "b"}); err == nil {
		t.Error("expected an error for a 422 response")
	}
	if err := sender.Send(context.Background(), Message{Subject: "s"}); err == nil {
		t.Error("expected an error when the recipient is missing")
	}
}
