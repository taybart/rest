// Package client provides a client for making HTTP requests.
package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httputil"
	"time"

	"github.com/gorilla/websocket"
	restlua "github.com/taybart/rest/lua"
	"github.com/taybart/rest/request"
)

type Client struct {
	client *http.Client
	ws     *websocket.Conn
	Config request.Config
	// Out is where after hooks print, defaults to stdout
	Out io.Writer
	// Cache keeps responses of requests with `cache` (in Run), nil disables it
	Cache *Cache
	// AlwaysExpect checks expect in Do even when the request has an after
	// hook (which otherwise has to check it, ex. lib.expected). The hook
	// still runs, then the expect error wins. Used by tests.
	AlwaysExpect bool
}

func New(config request.Config) (*Client, error) {
	client := http.Client{}
	if !config.NoCookies {
		jar, err := cookiejar.New(nil)
		if err != nil {
			return nil, err
		}
		client.Jar = jar
	}
	if config.NoFollowRedirect {
		client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}
	if config.InsecureNoVerifyTLS || len(config.Resolve) > 0 {
		resolver, err := request.ParseResolver(config.Resolve)
		if err != nil {
			return nil, err
		}
		t := http.DefaultTransport.(*http.Transport).Clone()
		if config.InsecureNoVerifyTLS {
			if t.TLSClientConfig == nil {
				t.TLSClientConfig = &tls.Config{}
			}
			t.TLSClientConfig.InsecureSkipVerify = true
		}
		if len(resolver) > 0 {
			t.DialContext = resolver.DialContext
			t.Proxy = resolver.Proxy
		}
		client.Transport = t
	}
	return &Client{
		client: &client,
		Config: config,
		Cache:  NewCache(DefaultCacheEntries),
	}, nil
}

// limits are a request's delay (0 without one), and its timeout or the
// config's (0 is no limit)
func (c *Client) limits(r request.Request) (delay, timeout time.Duration, err error) {
	if r.Delay != "" {
		if delay, err = time.ParseDuration(r.Delay); err != nil {
			return 0, 0, err
		}
	}
	if r.Timeout == "" {
		r.Timeout = c.Config.Timeout
	}
	timeout, err = request.ParseTimeout(r.Timeout)
	return max(delay, 0), timeout, err
}

// withTimeout is ctx with a timeout, if there is one (0 is no limit)
func withTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, timeout)
}

// timeoutError says which timeout it was, when err is the request's own
// (ctx's is the caller's)
func timeoutError(ctx context.Context, timeout time.Duration, err error) error {
	if timeout > 0 && ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("timed out after %s: %w", timeout, err)
	}
	return err
}

func (c *Client) Do(r request.Request) (string, map[string]any, error) {

	delay, timeout, err := c.limits(r)
	if err != nil {
		return "", nil, err
	}
	time.Sleep(delay)
	r.UserAgent = c.Config.UserAgent
	if c.Out != nil {
		r.Out = c.Out
	}

	req, err := r.Build()
	if err != nil {
		return "", nil, err
	}

	ctx, cancel := withTimeout(context.Background(), timeout)
	defer cancel()
	res, err := c.client.Do(req.WithContext(ctx))
	if err != nil {
		return "", nil, timeoutError(context.Background(), timeout, err)
	}
	if timeout > 0 {
		// read it all here, so the timeout is for the response, not the hook
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil {
			return "", nil, timeoutError(context.Background(), timeout, err)
		}
		res.Body = io.NopCloser(bytes.NewReader(body))
	}
	// run lua code if it exists
	if r.After != "" {
		var expectErr error
		if c.AlwaysExpect {
			body, err := io.ReadAll(res.Body)
			res.Body.Close()
			if err != nil {
				return "", nil, err
			}
			res.Body = io.NopCloser(bytes.NewReader(body))
			expectErr = checkExpectation(r, res)
			res.Body = io.NopCloser(bytes.NewReader(body))
		}
		exports, err := r.RunAfterHook(res, c.client.Jar)
		if expectErr != nil {
			return "", exports, expectErr
		}
		return "", exports, err
	}

	dumped, err := c.CheckExpectation(r, res)
	if err != nil {
		return "", nil, err
	}

	return dumped, nil, err
}

// Run sends a request like Do (with its expect and after hook), but instead of
// a dump, returns the response, and what the after hook exported and
// returned. It's safe to use concurrently.
func (c *Client) Run(r request.Request) (*restlua.RequestResult, error) {
	return c.RunContext(context.Background(), r)
}

// RunContext is Run, but stops (also the after hook) when ctx is done.
func (c *Client) RunContext(ctx context.Context, r request.Request) (*restlua.RequestResult, error) {
	delay, timeout, err := c.limits(r)
	if err != nil {
		return nil, err
	}
	r.UserAgent = c.Config.UserAgent
	if c.Out != nil {
		r.Out = c.Out
	}
	req, err := r.Build()
	if err != nil {
		return nil, err
	}
	send := func(ctx context.Context) (*http.Response, []byte, error) {
		if err := restlua.Sleep(ctx, delay); err != nil {
			return nil, nil, err
		}
		res, err := c.client.Do(req.WithContext(ctx))
		if err != nil {
			return nil, nil, err
		}
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		return res, body, err
	}
	// (the delay isn't part of the timeout)
	reqTimeout := timeout
	if timeout > 0 {
		reqTimeout += delay
	}
	reqCtx, cancel := withTimeout(ctx, reqTimeout)
	defer cancel()
	var res *http.Response
	var body []byte
	var entry *cacheEntry
	join := restlua.JoinsRequests(ctx) && (req.Method == http.MethodGet || req.Method == http.MethodHead)
	if (r.CacheTTL > 0 || join) && c.Cache != nil {
		res, body, entry, err = c.Cache.get(reqCtx, cacheKey(req, r.Body, c.client.Jar), r.CacheTTL, req, send)
	} else {
		res, body, err = send(reqCtx)
	}
	if err != nil {
		return nil, timeoutError(ctx, timeout, err)
	}
	reset := func() { res.Body = io.NopCloser(bytes.NewReader(body)) }

	reset()
	result := &restlua.RequestResult{Res: res, Body: body}
	if entry != nil {
		result.SharedJSON = entry.sharedJSON
	}
	if r.After != "" {
		result.Exports, result.Returns, err = r.RunAfterHookReturns(ctx, res, c.client.Jar)
	} else {
		err = checkExpectation(r, res)
	}
	reset()
	if err != nil {
		return nil, err
	}
	return result, nil
}

// CheckExpectation checks a request's expect block, and returns a dump of the
// response.
func (c *Client) CheckExpectation(r request.Request, res *http.Response) (string, error) {
	dumped, err := httputil.DumpResponse(res, true)
	if err != nil {
		return "", err
	}
	return string(dumped), checkExpectation(r, res)
}

func checkExpectation(r request.Request, res *http.Response) error {
	var body string
	if r.Expect != nil && len(r.Expect.Body) != 0 {
		b, err := io.ReadAll(res.Body)
		if err != nil {
			return err
		}
		defer res.Body.Close()
		body = string(b)
	}
	return request.CheckExpectation(r.Label, r.Expect, r.ExpectStatus, res.StatusCode, res.Header, body)
}
