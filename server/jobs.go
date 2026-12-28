package server

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/taybart/log"
	lua "github.com/taybart/midnight"
	"github.com/taybart/midnight/luaconv"
	restlua "github.com/taybart/rest/lua"
)

// Job is a script the server runs on its own: when it starts, and then every
// interval.
type Job struct {
	Name string `json:"name" hcl:"name,label"`
	// Every is the time between the starts of two runs (ex. "1m"), without
	// it the job runs once
	Every string `json:"every,omitempty" hcl:"every,optional"`
	// Timeout is how long a run can take (default: Every, or no limit for a
	// job that runs once)
	Timeout string `json:"timeout,omitempty" hcl:"timeout,optional"`
	Fn      string `json:"fn" hcl:"fn"`
	Lang    string `json:"-"`
	// set by the parser from Every and Timeout, 0 without them
	Interval time.Duration `json:"-"`
	Limit    time.Duration `json:"-"`
}

// schedule describes when a job runs, for logs
func (j *Job) schedule() string {
	if j.Interval <= 0 {
		return "once"
	}
	return "every " + j.Every
}

// startJobs starts the server's jobs, each in its own goroutine (so a job
// never overlaps itself). stop cancels them, and waits until they have.
func (s *Server) startJobs() (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for _, job := range s.Config.Jobs {
		// (dev mode restarts for every edit, which would run them all again)
		if s.dev != nil {
			log.Warnf("%sjob %q doesn't run in dev mode\n", s.logPrefix(), job.Name)
			continue
		}
		if !s.Config.Quiet {
			log.Infof("%sstarting job %q (%s)\n", s.logPrefix(), job.Name, job.schedule())
		}
		wg.Go(func() { s.jobLoop(ctx, job) })
	}
	return func() {
		cancel()
		wg.Wait()
	}
}

func (s *Server) jobLoop(ctx context.Context, job *Job) {
	for {
		start := time.Now()
		if err := s.runJob(ctx, job); err != nil && ctx.Err() == nil {
			log.Errorf("%sjob %q: %v\n", s.logPrefix(), job.Name, err)
		}
		if job.Interval <= 0 {
			return
		}
		if restlua.Sleep(ctx, untilNextRun(time.Since(start), job.Interval)) != nil {
			return
		}
	}
}

// untilNextRun is how long to wait after a run that took this long: until the
// next multiple of interval, skipping the ones it ran through.
func untilNextRun(took, interval time.Duration) time.Duration {
	late := took % interval
	// a run that's stopped by its timeout (interval, by default) ends just
	// after the next one should've started: that one is late, not skipped
	if took >= interval && late < min(interval/10, time.Second) {
		return 0
	}
	return interval - late
}

// runJob runs a job once, in a new lua state.
func (s *Server) runJob(ctx context.Context, job *Job) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	if job.Limit > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, job.Limit)
		defer cancel()
	}

	l := restlua.NewState()
	defer l.Close()
	stop, err := s.setupScript(l, luaconv.MapToTable(l, s.setupCtx))
	if err != nil {
		return err
	}
	defer stop()
	l.SetContext(ctx)
	err = execute(l, job.Fn, job.Lang)
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("timed out after %s: %w", job.Limit, err)
	}
	return err
}

// setupScript sets the globals of a script that isn't for a request (setup and
// jobs): the modules, kv, and rest, without rest.req. Call stop when it's done.
func (s *Server) setupScript(l *lua.LState, ctx *lua.LTable) (stop func(), err error) {
	if err := restlua.RegisterModules(l); err != nil {
		return nil, err
	}
	s.kvCacheLoader(l)
	rest := l.NewTable()
	l.SetGlobal("rest", rest)
	restlua.SetCtx(l, rest, ctx)
	stop = restlua.SetRequester(l, rest, s.Config.Requester)
	s.setWS(l, rest)
	return stop, nil
}
