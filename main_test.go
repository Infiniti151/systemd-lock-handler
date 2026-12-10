package main

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	systemd "github.com/coreos/go-systemd/v22/dbus"
	"github.com/godbus/dbus/v5"
)

func TestImportIntegrity(t *testing.T) {
	t.Run("VerifySystemdImport", func(t *testing.T) {
		var conn *systemd.Conn
		pkgPath := reflect.TypeOf(conn).Elem().PkgPath()
		expectedPath := "github.com/coreos/go-systemd/v22/dbus"

		if pkgPath != expectedPath {
			t.Errorf("❌ FAIL: Systemd type coming from wrong path: %s", pkgPath)
		} else {
			t.Logf("✅ PASS: Systemd correctly linked to %s", pkgPath)
		}
	})

	t.Run("VerifyGodbusImport", func(t *testing.T) {
		var conn *dbus.Conn
		pkgPath := reflect.TypeOf(conn).Elem().PkgPath()
		expectedPath := "github.com/godbus/dbus/v5"

		if pkgPath != expectedPath {
			t.Errorf("❌ FAIL: Godbus type coming from wrong path: %s", pkgPath)
		} else {
			t.Logf("✅ PASS: Godbus correctly linked to %s", pkgPath)
		}
	})
}

func TestSystemdUserConnection(t *testing.T) {
	t.Run("NewUserConnectionContext", func(t *testing.T) {
		ctx := context.Background()
		conn, err := systemd.NewUserConnectionContext(ctx)
		if err != nil {
			t.Logf("⚠️  SKIP: Systemd User Bus connection failed (expected if not in session): %v", err)
			t.SkipNow()
		}
		defer conn.Close()
		t.Log("✅ SUCCESS: Systemd User Connection established")
	})
}

func TestDbusSystemBus(t *testing.T) {
	t.Run("ConnectSystemBus", func(t *testing.T) {
		conn, err := dbus.ConnectSystemBus()
		if err != nil {
			t.Logf("⚠️  SKIP: System D-Bus not available: %v", err)
			t.SkipNow()
		}
		defer conn.Close()
		t.Log("✅ SUCCESS: System D-Bus connection established")
	})
}

func TestLockedHintLogic(t *testing.T) {
	tests := []struct {
		name       string
		body       []interface{}
		wantLocked bool
		shouldFail bool
	}{
		{
			name: "Valid Locked (True)",
			body: []interface{}{
				"org.freedesktop.login1.Session",
				map[string]dbus.Variant{"LockedHint": dbus.MakeVariant(true)},
			},
			wantLocked: true,
		},
		{
			name: "Valid Unlocked (False)",
			body: []interface{}{
				"org.freedesktop.login1.Session",
				map[string]dbus.Variant{"LockedHint": dbus.MakeVariant(false)},
			},
			wantLocked: false,
		},
		{
			name: "Missing Property",
			body: []interface{}{
				"org.freedesktop.login1.Session",
				map[string]dbus.Variant{"OtherProp": dbus.MakeVariant(true)},
			},
			shouldFail: true,
		},
		{
			name: "Wrong Type (Int)",
			body: []interface{}{
				"org.freedesktop.login1.Session",
				map[string]dbus.Variant{"LockedHint": dbus.MakeVariant(1)},
			},
			shouldFail: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			locked, ok := parseLockedHint(tt.body)
			if ok == tt.shouldFail {
				t.Fatalf("❌ FAIL: Got ok=%v, want %v", ok, !tt.shouldFail)
			}
			if ok && locked != tt.wantLocked {
				t.Errorf("❌ FAIL: Got %v, want %v", locked, tt.wantLocked)
			}
		})
	}
}

func sleepSignal(body ...interface{}) *dbus.Signal {
	return &dbus.Signal{Name: "PrepareForSleep", Body: body}
}

func signalChannel(signals ...*dbus.Signal) <-chan *dbus.Signal {
	c := make(chan *dbus.Signal, len(signals))
	for _, s := range signals {
		c <- s
	}
	close(c)
	return c
}

func TestWaitPrepareForSleep(t *testing.T) {
	tests := []struct {
		name    string
		signals []*dbus.Signal
		wantErr bool
	}{
		{"Skips non-matching signal", []*dbus.Signal{sleepSignal(false), sleepSignal(true)}, false},
		{"Only non-matching signals", []*dbus.Signal{sleepSignal(false)}, true},
		{"Closed channel", nil, true},
		{"Empty body", []*dbus.Signal{sleepSignal()}, true},
		{"Non-boolean body", []*dbus.Signal{sleepSignal("true")}, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := waitPrepareForSleep(signalChannel(tt.signals...), true)
			if (err != nil) != tt.wantErr {
				t.Errorf("❌ FAIL: Got error %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestHandleSleepCycle(t *testing.T) {
	full := []*dbus.Signal{sleepSignal(true), sleepSignal(false)}

	tests := []struct {
		name    string
		signals []*dbus.Signal
		doSleep bool
		doWake  bool
		want    []string
		wantErr bool
	}{
		{"Both enabled", full, true, true, []string{"sleep.target busy=1", "release", "wake.target busy=1"}, false},
		{"Sleep disabled", full, false, true, []string{"release", "wake.target busy=0"}, false},
		{"Wake disabled", full, true, false, []string{"sleep.target busy=1", "release"}, false},
		{"No signals", nil, true, true, []string{"release"}, true},
		{"No wake signal", full[:1], true, true, []string{"sleep.target busy=1", "release"}, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isSleeping.Store(0)
			before := suspendEvents.Load()

			var got []string
			trigger := func(target string) error {
				busy := "0"
				if isSleeping.Load() == 1 {
					busy = "1"
				}
				got = append(got, target+" busy="+busy)
				return nil
			}
			release := func() { got = append(got, "release") }

			err := handleSleepCycle(signalChannel(tt.signals...), tt.doSleep, tt.doWake, trigger, release)

			if (err != nil) != tt.wantErr {
				t.Errorf("❌ FAIL: Got error %v, wantErr %v", err, tt.wantErr)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("❌ FAIL: Got %v, want %v", got, tt.want)
			}
			// One event per PrepareForSleep signal, whatever the flags
			if n := suspendEvents.Load() - before; n != int64(len(tt.signals)) {
				t.Errorf("❌ FAIL: Counted %d suspend events, want %d", n, len(tt.signals))
			}
			if isSleeping.Load() != 0 {
				t.Error("❌ FAIL: State should be reset after the cycle")
			}
		})
	}
}

func TestLockMonitor(t *testing.T) {
	type event struct {
		locked, sleeping, cooling bool
		suspends                  int64
		want                      string
	}

	tests := []struct {
		name             string
		doLock, doUnlock bool
		strictUnlock     bool
		events           []event
	}{
		{"Lock then unlock", true, true, false, []event{
			{locked: true, want: "lock.target"},
			{locked: false, want: "unlock.target"},
		}},
		{"Unchanged state", true, true, false, []event{
			{locked: false, want: ""},
		}},
		{"Flags disabled", false, false, false, []event{
			{locked: true, want: ""},
			{locked: false, want: ""},
		}},
		{"Unlock after lock during sleep", true, true, false, []event{
			{locked: true, sleeping: true, want: ""},
			{locked: false, want: "unlock.target"},
		}},
		{"Unlock after lock during cooldown", true, true, false, []event{
			{locked: true, cooling: true, want: ""},
			{locked: false, want: "unlock.target"},
		}},
		{"Strict: normal lock and unlock", true, true, true, []event{
			{locked: true, want: "lock.target"},
			{locked: false, want: "unlock.target"},
		}},
		{"Strict: locked by suspend", true, true, true, []event{
			{locked: true, sleeping: true, suspends: 1, want: ""},
			{locked: false, suspends: 2, want: ""},
			{locked: true, suspends: 2, want: "lock.target"},
			{locked: false, suspends: 2, want: "unlock.target"},
		}},
		{"Strict: locked during resume cooldown", true, true, true, []event{
			{locked: true, cooling: true, suspends: 2, want: ""},
			{locked: false, suspends: 2, want: ""},
		}},
		{"Strict: locked before suspend", true, true, true, []event{
			{locked: true, want: "lock.target"},
			{locked: false, suspends: 2, want: ""},
		}},
		{"Not strict: locked before suspend", true, true, false, []event{
			{locked: true, want: "lock.target"},
			{locked: false, suspends: 2, want: "unlock.target"},
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := lockMonitor{doLock: tt.doLock, doUnlock: tt.doUnlock, strictUnlock: tt.strictUnlock}
			for i, e := range tt.events {
				if got := m.next(e.locked, e.sleeping, e.cooling, e.suspends); got != e.want {
					t.Errorf("❌ FAIL [event %d]: Got %q, want %q", i, got, e.want)
				}
			}
		})
	}
}

func TestStartSystemdUserUnit(t *testing.T) {
	t.Run("Handle Missing Unit Error", func(t *testing.T) {
		err := StartSystemdUserUnit("non-existent-unit-12345.target")
		if err == nil {
			t.Error("❌ FAIL: Expected error for non-existent unit, but got nil")
		} else {
			t.Logf("✅ PASS: Correctly caught error: %v", err)
		}
	})
}

func TestDebouncer(t *testing.T) {
	var d debouncer
	start := time.Now()

	steps := []struct {
		name   string
		target string
		after  time.Duration
		want   bool
	}{
		{"First lock", "lock.target", 0, true},
		{"Repeated lock", "lock.target", time.Second, false},
		{"Quick unlock", "unlock.target", time.Second, true},
		{"Lock again", "lock.target", time.Second, true},
		{"Lock after cooldown", "lock.target", time.Second + cooldown, true},
	}

	// Steps run in order and share state
	for _, s := range steps {
		if got := d.allow(s.target, start.Add(s.after)); got != s.want {
			t.Errorf("❌ FAIL [%s]: Got %v, want %v", s.name, got, s.want)
		}
	}
}

func TestResumeCooldown(t *testing.T) {
	markResume()
	if !inResumeCooldown() {
		t.Error("❌ FAIL: Should be in cooldown right after resume")
	}

	old := time.Now().Add(-resumeCooldown)
	lastResume.Store(&old)
	if inResumeCooldown() {
		t.Error("❌ FAIL: Cooldown should have expired")
	}
}

func TestFindSession(t *testing.T) {
	session := func(user string, path dbus.ObjectPath) []interface{} {
		return []interface{}{"id", uint32(1000), user, "seat0", path}
	}

	type props struct {
		sType  string
		active bool
	}
	known := map[dbus.ObjectPath]props{
		"/other":    {"wayland", true},
		"/tty":      {"tty", true},
		"/inactive": {"x11", false},
		"/wayland":  {"wayland", true},
		"/x11":      {"x11", true},
	}
	lookup := func(p dbus.ObjectPath) (string, bool, error) {
		v, ok := known[p]
		if !ok {
			return "", false, errors.New("no such session")
		}
		return v.sType, v.active, nil
	}

	tests := []struct {
		name     string
		sessions [][]interface{}
		want     dbus.ObjectPath
	}{
		{"Skips other users", [][]interface{}{session("bob", "/other"), session("alice", "/x11")}, "/x11"},
		{"Skips TTY and inactive", [][]interface{}{session("alice", "/tty"), session("alice", "/inactive"), session("alice", "/wayland")}, "/wayland"},
		{"Skips failed lookups", [][]interface{}{session("alice", "/gone"), session("alice", "/wayland")}, "/wayland"},
		{"Skips short entries", [][]interface{}{{"id"}, session("alice", "/wayland")}, "/wayland"},
		{"No match", [][]interface{}{session("alice", "/tty")}, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, _ := findSession(tt.sessions, "alice", lookup); got != tt.want {
				t.Errorf("❌ FAIL: Got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLoggingPrefixes(t *testing.T) {
	tests := []struct {
		level  string
		prefix string
		want   string
	}{
		{"info", infoPrefix, "<6>[OK] test 1"},
		{"warn", warnPrefix, "<4>[!] test 1"},
		{"error", errorPrefix, "<3>[ERROR] test 1"},
	}

	for _, tt := range tests {
		t.Run(tt.level, func(t *testing.T) {
			if got := formatLog(tt.prefix, "test %d", 1); got != tt.want {
				t.Errorf("❌ FAIL: Got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestStopSystemdUserUnit(t *testing.T) {
	t.Run("Handle Missing Unit on Stop", func(t *testing.T) {
		err := StopSystemdUserUnit("ghost-unit-999.target")
		if err == nil {
			t.Error("❌ FAIL: Expected error when stopping non-existent unit")
		} else {
			t.Logf("✅ PASS: Correctly handled stop error: %v", err)
		}
	})
}

func TestTriggerExclusive(t *testing.T) {
	oldStart, oldStop := startUnit, stopUnit
	t.Cleanup(func() { startUnit, stopUnit = oldStart, oldStop })

	var mu sync.Mutex
	var started, stopped []string
	startUnit = func(unit string) error {
		started = append(started, unit)
		return nil
	}
	stopUnit = func(unit string) error {
		mu.Lock()
		defer mu.Unlock()
		stopped = append(stopped, unit)
		return nil
	}

	if err := TriggerExclusive("lock.target"); err != nil {
		t.Fatalf("❌ FAIL: %v", err)
	}

	slices.Sort(stopped)
	if want := []string{"lock.target"}; !slices.Equal(started, want) {
		t.Errorf("❌ FAIL: Started %v, want %v", started, want)
	}
	if want := []string{"sleep.target", "unlock.target", "wake.target"}; !slices.Equal(stopped, want) {
		t.Errorf("❌ FAIL: Stopped %v, want %v", stopped, want)
	}
}
