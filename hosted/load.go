package hosted

import (
	"net/http"
	"strconv"
	"time"
)

const (
	// keptPerHost is how many open connections the server keeps to the API and to the sign-in
	// service. The default of net/http is two, which a few dozen agents exhaust: each call
	// beyond them opens a connection and closes it.
	keptPerHost = 64
	// maxAtOnce is the number of calls of agents served together when Config.MaxAtOnce is zero.
	// A call under way holds about 100 KiB, so these hold about 100 MiB.
	maxAtOnce = 1024
	// maxBody is the size a call of an agent may have when Config.MaxBody is zero. A call
	// carries at most the files of a project, given by their content.
	maxBody = 8 << 20
	// busyFor is what an agent refused for the load is told to wait, in seconds.
	busyFor = 1
)

// platformClient is the client of the server when none is given.
func platformClient() *http.Client {
	transport := &http.Transport{Proxy: http.ProxyFromEnvironment, ForceAttemptHTTP2: true}
	if standard, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = standard.Clone()
	}
	transport.MaxIdleConns = 4 * keptPerHost
	transport.MaxIdleConnsPerHost = keptPerHost
	transport.IdleConnTimeout = 90 * time.Second
	return &http.Client{Timeout: 60 * time.Second, Transport: transport}
}

// bounded gives what serves at most atOnce calls together, each of at most body bytes; the
// handlers it wraps share the first limit. A call over it is answered 503 at once, with the time to
// wait: the agent tries again, and the calls under way keep the memory and the connections they need.
func bounded(atOnce int, body int64) func(http.Handler) http.Handler {
	if atOnce <= 0 {
		atOnce = maxAtOnce
	}
	if body <= 0 {
		body = maxBody
	}
	slots := make(chan struct{}, atOnce)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			default:
				w.Header().Set("Retry-After", strconv.Itoa(busyFor))
				http.Error(w, "the server is busy: try again in a moment", http.StatusServiceUnavailable)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, body)
			next.ServeHTTP(w, r)
		})
	}
}
