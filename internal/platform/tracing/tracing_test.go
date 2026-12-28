package tracing

import (
	"context"
	"testing"
)

func TestSetupAndShutdown(t *testing.T) {
	shutdown, err := Setup(context.Background(), "payments-test", "test", "")
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	if shutdown == nil {
		t.Fatal("expected a shutdown function")
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}

func TestSetupWithOTLPEndpoint(t *testing.T) {
	shutdown, err := Setup(context.Background(), "payments-test", "test", "http://127.0.0.1:4318")
	if err != nil {
		t.Fatalf("setup with OTLP: %v", err)
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}
