package restlua

import (
	"context"
	"math"
	"strconv"
	"time"

	lua "github.com/taybart/midnight"
)

// stateCtx is the context a script runs with (a job's, see server/jobs.go),
// most don't have one
func stateCtx(l *lua.LState) context.Context {
	if ctx := l.Context(); ctx != nil {
		return ctx
	}
	return context.Background()
}

// Sleep waits for d, or until ctx is done (then it returns its error).
func Sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// registerSleep sets the global sleep(seconds | "500ms")
func registerSleep(l *lua.LState) {
	l.SetGlobal("sleep", l.NewFunction(func(l *lua.LState) int {
		d, ok := sleepDuration(l.Get(1))
		if !ok {
			l.ArgError(1, `expected seconds (ex. 0.5) or a duration (ex. "500ms")`)
		}
		if err := Sleep(stateCtx(l), d); err != nil {
			l.RaiseError("sleep: %s", err.Error())
		}
		return 0
	}))
}

func sleepDuration(v lua.LValue) (time.Duration, bool) {
	var seconds float64
	switch v := v.(type) {
	case lua.LNumber:
		seconds = float64(v)
	case lua.LString:
		if d, err := time.ParseDuration(string(v)); err == nil {
			return d, true
		}
		// (a number as a string, ex. a cli flag)
		var err error
		if seconds, err = strconv.ParseFloat(string(v), 64); err != nil {
			return 0, false
		}
	default:
		return 0, false
	}
	switch ns := seconds * float64(time.Second); {
	case math.IsNaN(ns):
		return 0, false
	case ns <= 0:
		return 0, true
	case ns >= math.MaxInt64: // (ex. math.huge)
		return math.MaxInt64, true
	default:
		return time.Duration(ns), true
	}
}
