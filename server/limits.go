package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/taybart/log"
)

// DefaultMaxBody is the biggest request body handlers read, without max_body.
// Bodies are read into memory before a script runs, so without a limit one
// request can use all of it.
const DefaultMaxBody = 10 << 20

// statusClientClosed is what's logged for a request whose client left before
// it was done (nginx's code for it, the client never sees it)
const statusClientClosed = 499

// abandonGrace is how much longer a response that can be cached is worked on
// after its client left: the next one gets it, but a crawler that hangs up on
// every page can't pile them up.
const abandonGrace = 5 * time.Second

// ParseSize parses a size like "512KB", "10MB", or "1GB" (or bytes, without a
// unit). Units are powers of 1024.
func ParseSize(s string) (int64, error) {
	num, unit := strings.ToUpper(strings.TrimSpace(s)), int64(1)
	for _, u := range []struct {
		suffix string
		size   int64
	}{{"KB", 1 << 10}, {"MB", 1 << 20}, {"GB", 1 << 30}, {"B", 1}} {
		if n, ok := strings.CutSuffix(num, u.suffix); ok {
			num, unit = strings.TrimSpace(n), u.size
			break
		}
	}
	n, err := strconv.ParseInt(num, 10, 64)
	if err != nil || n < 0 || n > math.MaxInt64/unit {
		return 0, fmt.Errorf(`expected a size (ex. "10MB"), got %q`, s)
	}
	return n * unit, nil
}

// maxBody is the config's max_body in bytes, 0 for no limit.
func (c Config) maxBody() (int64, error) {
	if c.MaxBody == "" {
		return DefaultMaxBody, nil
	}
	n, err := ParseSize(c.MaxBody)
	if err != nil {
		return 0, fmt.Errorf("max_body: %w", err)
	}
	return n, nil
}

// limitBody makes reading more of a request's body than max_body an error (see
// tooLarge).
func (s *Server) limitBody(fn http.HandlerFunc) http.HandlerFunc {
	limit, err := s.Config.maxBody()
	if err != nil {
		panic(err) // (the parser checks it)
	}
	if limit == 0 {
		return fn
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, limit)
		}
		fn(w, r)
	}
}

// tooLarge is the response for an error from reading a body that's over the
// limit, false if err is something else.
func tooLarge(err error) (Response, bool) {
	var tooBig *http.MaxBytesError
	if !errors.As(err, &tooBig) {
		return Response{}, false
	}
	body, _ := json.Marshal(map[string]string{
		"error": fmt.Sprintf("the request body is over the limit (%d bytes)", tooBig.Limit),
	})
	return Response{
		Status:  http.StatusRequestEntityTooLarge,
		Headers: map[string]string{"Content-Type": "application/json"},
		Body:    body,
	}, true
}

// readsBody is whether a handler reads the request's body into memory: a plain
// proxy streams it, so it isn't limited.
func (h *Handler) readsBody() bool {
	return h.Proxy == nil || len(h.Middleware) > 0 || h.Fn != "" || h.Page != "" || (h.Expect != nil && h.Expect.Body != "")
}

// scriptContext is what stops a request's script (what it waits for, see
// restlua.SetRequestContext) once its client left. Only for GET and HEAD:
// others can change things, and shouldn't be stopped halfway. Call cancel when
// the script is done.
func scriptContext(req *http.Request, cacheable bool) (ctx context.Context, cancel func()) {
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		return context.WithoutCancel(req.Context()), func() {}
	}
	if !cacheable {
		return context.WithCancel(req.Context())
	}
	ctx, stop := context.WithCancel(context.WithoutCancel(req.Context()))
	unwatch := context.AfterFunc(req.Context(), func() {
		timer := time.NewTimer(abandonGrace)
		defer timer.Stop()
		select {
		case <-timer.C:
			stop()
		case <-ctx.Done():
		}
	})
	return ctx, func() {
		unwatch()
		stop()
	}
}

// abandoned is whether err is only because the request's client left.
func abandoned(req *http.Request, err error) bool {
	// (lua errors are only text)
	return req.Context().Err() != nil && strings.Contains(err.Error(), context.Canceled.Error())
}

// scriptFailed answers a request whose script (or reading its body) failed.
func (s *Server) scriptFailed(w http.ResponseWriter, r *http.Request, err error) {
	if res, ok := tooLarge(err); ok {
		log.Warnf("%s%s %s: %v\n", s.logPrefix(), r.Method, r.URL.Path, err)
		writeHandlerResponse(w, res)
		return
	}
	if abandoned(r, err) {
		w.WriteHeader(statusClientClosed)
		return
	}
	// a script error is the server's (the error is only logged, it can have script
	// source in it, except in dev mode, where the browser shows it too)
	log.Error(err)
	if s.dev != nil {
		writeHandlerResponse(w, s.dev.errorResponse(r, err))
		return
	}
	w.WriteHeader(http.StatusInternalServerError)
}

// renderWait is how long a request waits for its turn with max_renders, before
// it gets a 503
const renderWait = 5 * time.Second

var errBusy = errors.New("too many requests are running")

// startRender waits until a request can run lua (see max_renders): each one
// takes memory, and usually waits for something else. Call done when it's
// finished. Waiting is cheap, and cached responses don't need a turn.
func (s *Server) startRender(ctx context.Context) (waited bool, done func(), err error) {
	if s.renders == nil {
		return false, func() {}, nil
	}
	done = func() { <-s.renders }
	select {
	case s.renders <- struct{}{}:
		return false, done, nil
	default:
	}
	timer := time.NewTimer(renderWait)
	defer timer.Stop()
	select {
	case s.renders <- struct{}{}:
		return true, done, nil
	case <-ctx.Done():
		return true, nil, ctx.Err()
	case <-timer.C:
		return true, nil, errBusy
	}
}

func busyResponse() Response {
	return Response{
		Status: http.StatusServiceUnavailable,
		Headers: map[string]string{
			"Content-Type":  "text/plain; charset=utf-8",
			"Cache-Control": "no-store",
			"Retry-After":   strconv.Itoa(int(renderWait.Seconds())),
		},
		Body: []byte("too busy, try again in a few seconds\n"),
	}
}
