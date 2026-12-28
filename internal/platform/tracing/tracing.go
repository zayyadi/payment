// Package tracing installs an OpenTelemetry TracerProvider (PRD N-12). With an
// OTLP endpoint configured it exports there; otherwise it writes spans to stdout
// (development).
package tracing

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/exporters/stdout/stdouttrace"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// Setup installs a TracerProvider and returns its Shutdown. If otlpEndpoint is
// set (e.g. http://localhost:4318) spans go there via OTLP/HTTP; otherwise they
// are printed to stdout. Call the returned function on exit to flush spans.
func Setup(ctx context.Context, service, env, otlpEndpoint string) (func(context.Context) error, error) {
	var (
		exp sdktrace.SpanExporter
		err error
	)
	if strings.TrimSpace(otlpEndpoint) != "" {
		exp, err = newOTLPExporter(ctx, otlpEndpoint)
	} else {
		exp, err = stdouttrace.New(stdouttrace.WithPrettyPrint())
	}
	if err != nil {
		return nil, fmt.Errorf("tracing: exporter: %w", err)
	}

	res := resource.NewWithAttributes("",
		attribute.String("service.name", service),
		attribute.String("deployment.environment", env),
	)
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exp),
		sdktrace.WithResource(res),
	)
	otel.SetTracerProvider(tp)
	return tp.Shutdown, nil
}

func newOTLPExporter(ctx context.Context, endpoint string) (sdktrace.SpanExporter, error) {
	host := endpoint
	insecure := true
	if u, err := url.Parse(endpoint); err == nil && u.Host != "" {
		host = u.Host
		insecure = u.Scheme != "https"
	} else {
		host = strings.TrimPrefix(strings.TrimPrefix(endpoint, "http://"), "https://")
		insecure = !strings.HasPrefix(endpoint, "https://")
	}
	opts := []otlptracehttp.Option{otlptracehttp.WithEndpoint(host)}
	if insecure {
		opts = append(opts, otlptracehttp.WithInsecure())
	}
	return otlptracehttp.New(ctx, opts...)
}
