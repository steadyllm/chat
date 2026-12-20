package tracing

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
)

func TestSemconvMatchesSDKResourceSchema(t *testing.T) {
	if got, want := resource.Default().SchemaURL(), semconv.SchemaURL; got != want {
		t.Fatalf("tracing.go imports semconv %s but otel/sdk builds resources as %s; bump the import", want, got)
	}
}

// Exercise the resource merge in Init itself. A matching import in this test
// alone would not catch a stale semconv import in tracing.go.
func TestInitProviderLifecycle(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	endpoint := "http://" + listener.Addr().String()
	disabled := false
	for _, tc := range []struct {
		name         string
		cfg          Config
		wantProvider bool
	}{
		{"unconfigured", Config{}, false},
		{"explicitly disabled", Config{Enabled: &disabled, Protocol: "http", Endpoint: endpoint}, false},
		{"http", Config{Protocol: "http", Endpoint: endpoint, Insecure: true}, true},
		{"grpc", Config{Protocol: "grpc", Endpoint: endpoint, Insecure: true}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			previous := otel.GetTracerProvider()
			propagator := otel.GetTextMapPropagator()
			t.Cleanup(func() {
				if otel.GetTracerProvider() != previous {
					otel.SetTracerProvider(previous)
				}
				otel.SetTextMapPropagator(propagator)
			})

			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			shutdown, err := Init(ctx, tc.cfg)
			// A nootlp sidecar still returns a usable no-op shutdown.
			wantProvider := tc.wantProvider
			if wantProvider && errors.Is(err, ErrExporterUnavailable) {
				wantProvider = false
			} else if err != nil {
				t.Fatalf("Init: %v", err)
			}
			if shutdown == nil {
				t.Fatal("Init returned no shutdown function")
			}
			current := otel.GetTracerProvider()
			if wantProvider {
				if _, ok := current.(*sdktrace.TracerProvider); !ok || current == previous {
					t.Errorf("Init did not install a new SDK tracer provider, got %T", current)
				}
			} else if current != previous {
				t.Error("disabled tracing replaced the global tracer provider")
			}
			if err := shutdown(ctx); err != nil {
				t.Fatalf("shutdown: %v", err)
			}
		})
	}
}

func TestEnabledUsesEndpointWhenFlagUnset(t *testing.T) {
	if !enabled(Config{Endpoint: "127.0.0.1:4317"}) {
		t.Fatal("expected endpoint to enable tracing when enabled flag is unset")
	}
}

func TestEnabledFlagOverridesEndpoint(t *testing.T) {
	disabled := false
	if enabled(Config{Enabled: &disabled, Endpoint: "127.0.0.1:4317"}) {
		t.Fatal("expected explicit disabled flag to override endpoint")
	}
}

func TestInitRequiresEndpointWhenExplicitlyEnabled(t *testing.T) {
	enabled := true
	if _, err := Init(t.Context(), Config{Enabled: &enabled}); err == nil {
		t.Fatal("expected endpoint validation error")
	}
}

func TestParseHeaders(t *testing.T) {
	headers := parseHeaders("authorization=Bearer token, x-tenant = deeix-chat, invalid")
	if headers["authorization"] != "Bearer token" {
		t.Fatalf("unexpected authorization header: %q", headers["authorization"])
	}
	if headers["x-tenant"] != "deeix-chat" {
		t.Fatalf("unexpected tenant header: %q", headers["x-tenant"])
	}
	if _, ok := headers["invalid"]; ok {
		t.Fatal("expected malformed header item to be ignored")
	}
}
