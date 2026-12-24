package restlua

import (
	"context"
	"testing"
	"time"
)

func TestSleep(t *testing.T) {
	for code, want := range map[string]time.Duration{
		`sleep(0.05)`:   50 * time.Millisecond,
		`sleep("50ms")`: 50 * time.Millisecond,
		`sleep("0.05")`: 50 * time.Millisecond,
		`sleep(0)`:      0,
		`sleep(-1)`:     0,
	} {
		l := NewState()
		if err := RegisterModules(l); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		if err := Exec(l, code, LangLua); err != nil {
			t.Errorf("%s: %v", code, err)
		}
		if took := time.Since(start); took < want || took > want+time.Second {
			t.Errorf("%s took %s", code, took)
		}
		l.Close()
	}

	l := NewState()
	defer l.Close()
	if err := RegisterModules(l); err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{`sleep()`, `sleep("soon")`, `sleep({})`, `sleep(0/0)`} {
		if err := Exec(l, code, LangLua); err == nil {
			t.Errorf("%s: no error", code)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	l.SetContext(ctx)
	start := time.Now()
	if err := Exec(l, `sleep(math.huge)`, LangLua); err == nil || time.Since(start) > 2*time.Second {
		t.Errorf("a done context didn't stop sleep: %v after %s", err, time.Since(start))
	}
}
