package hosted

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	otellog "go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/trace"

	"github.com/cml-x/rmia-cli/internal/cli"
)

// The server reports through the OpenTelemetry providers of the process: one span and one line
// of log per request, one of each per tool called, and the trace carried on to the platform.
// The program that serves the handler installs the providers; with none, nothing is recorded.
//
// Neither the tokens, nor the query of an address (a sign-in returns its code there), nor what
// a tool is given or answers are reported, but for where and when a reading of RMIA Observe looked.
const (
	// TelemetryScope names what the server reports.
	TelemetryScope = "github.com/cml-x/rmia-cli/hosted"
	// IgnoredPaths are the addresses that are not reported, unless OTEL_IGNORE_PATHS says otherwise.
	IgnoredPaths = healthPath + "," + iconPath

	ignoredPathsEnvVar = "OTEL_IGNORE_PATHS"
	toolsCall          = "tools/call"
	maxToolName        = 64
	outcomeOK          = "ok"
	outcomeError       = "error"
	unmatched          = "unmatched"
)

func ignoredPaths() []string {
	raw := os.Getenv(ignoredPathsEnvVar)
	if raw == "" {
		raw = IgnoredPaths
	}
	var paths []string
	for _, p := range strings.Split(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			paths = append(paths, p)
		}
	}
	return paths
}

func isIgnored(path string, ignored []string) bool {
	for _, p := range ignored {
		if path == p || strings.HasSuffix(path, p) {
			return true
		}
	}
	return false
}

// answer keeps the status of a response; it stays a stream for the tools that answer as one.
type answer struct {
	http.ResponseWriter
	status int
}

func (a *answer) WriteHeader(status int) {
	a.status = status
	a.ResponseWriter.WriteHeader(status)
}

func (a *answer) Flush() { _ = http.NewResponseController(a.ResponseWriter).Flush() }

func (a *answer) Unwrap() http.ResponseWriter { return a.ResponseWriter }

type queryKey struct{}

// routeOf is the route a request matched, without its method.
func routeOf(r *http.Request) string {
	if _, path, found := strings.Cut(r.Pattern, "/"); found {
		return "/" + path
	}
	return unmatched
}

// observed reports each request served by next, named after its route so that one route is
// one name whatever the address asked.
func observed(next http.Handler) http.Handler {
	ignored := ignoredPaths()
	logger := otel.GetLoggerProvider().Logger(TelemetryScope)

	served := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if query, held := r.Context().Value(queryKey{}).(string); held {
			r.URL.RawQuery = query
		}
		started := time.Now()
		seen := &answer{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(seen, r)

		route := routeOf(r)
		trace.SpanFromContext(r.Context()).SetAttributes(attribute.String("http.route", route))

		severity, text := otellog.SeverityInfo, "INFO"
		if seen.status >= http.StatusInternalServerError {
			severity, text = otellog.SeverityError, "ERROR"
		}
		var record otellog.Record
		record.SetTimestamp(started)
		record.SetObservedTimestamp(time.Now())
		record.SetSeverity(severity)
		record.SetSeverityText(text)
		record.SetBody(attribute.StringValue(r.Method + " " + route + " " + http.StatusText(seen.status)))
		record.AddAttributes(
			attribute.String("http.request.method", r.Method),
			attribute.String("http.route", route),
			attribute.Int("http.response.status_code", seen.status),
			attribute.Int64("duration_ms", time.Since(started).Milliseconds()),
		)
		logger.Emit(r.Context(), record)
	})

	traced := otelhttp.NewHandler(served, "mcp",
		// Asked again once the request is served, when its route is known.
		otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string { return r.Method + " " + routeOf(r) }),
	)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isIgnored(r.URL.Path, ignored) {
			next.ServeHTTP(w, r)
			return
		}
		// The query stays out of the span: it is taken off while the span is opened, then put back.
		without := *r.URL
		without.RawQuery = ""
		kept := r.WithContext(context.WithValue(r.Context(), queryKey{}, r.URL.RawQuery))
		kept.URL = &without
		kept.RequestURI = (&url.URL{Path: without.Path, RawPath: without.RawPath}).RequestURI()
		traced.ServeHTTP(w, kept)
	})
}

// carrying gives a client that carries the trace of a request on to the platform.
func carrying(client *http.Client) *http.Client {
	base := client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	traced := *client
	traced.Transport = otelhttp.NewTransport(base)
	return &traced
}

// toolsObserved reports each tool called in a request, under the span of that request, with
// who called it. It says how the call ended, never what it answered; see observedScope for the
// little it says of what it was given.
func toolsObserved() mcp.Middleware {
	tracer := otel.Tracer(TelemetryScope)
	logger := otel.GetLoggerProvider().Logger(TelemetryScope)

	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method != toolsCall {
				return next(ctx, method, req)
			}
			name := ""
			var scope []attribute.KeyValue
			if params, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok && params != nil {
				name = params.Name
				scope = observedScope(params)
			}
			if len(name) > maxToolName {
				name = name[:maxToolName]
			}
			user, organization := "", ""
			if extra := req.GetExtra(); extra != nil && extra.TokenInfo != nil {
				user = extra.TokenInfo.UserID
				claims, _ := extra.TokenInfo.Extra[claimsKey].(map[string]any)
				if org := cli.OrganizationOf(claims); org != nil {
					organization = org.ID
				}
			}
			attrs := []attribute.KeyValue{
				attribute.String("mcp.method.name", method),
				attribute.String("gen_ai.tool.name", name),
				attribute.String("user.id", user),
				attribute.String("rmia.organization.id", organization),
			}
			attrs = append(attrs, scope...)
			started := time.Now()
			ctx, span := tracer.Start(ctx, method+" "+name, trace.WithAttributes(attrs...))
			result, err := next(ctx, method, req)

			outcome, severity, text := outcomeOK, otellog.SeverityInfo, "INFO"
			if called, ok := result.(*mcp.CallToolResult); err != nil || (ok && called != nil && called.IsError) {
				outcome, severity, text = outcomeError, otellog.SeverityWarn, "WARN"
				span.SetStatus(codes.Error, "the tool answered an error")
			}
			span.SetAttributes(attribute.String("rmia.outcome", outcome))
			span.End()

			var record otellog.Record
			record.SetTimestamp(started)
			record.SetObservedTimestamp(time.Now())
			record.SetSeverity(severity)
			record.SetSeverityText(text)
			record.SetBody(attribute.StringValue(method + " " + name + " " + outcome))
			record.AddAttributes(attrs...)
			record.AddAttributes(
				attribute.String("rmia.outcome", outcome),
				attribute.Int64("duration_ms", time.Since(started).Milliseconds()),
			)
			logger.Emit(ctx, record)
			return result, err
		}
	}
}
