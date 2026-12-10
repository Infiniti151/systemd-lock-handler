package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/user"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coreos/go-systemd/v22/daemon"
	systemd "github.com/coreos/go-systemd/v22/dbus"
	"github.com/coreos/go-systemd/v22/login1"
	dbus "github.com/godbus/dbus/v5"
)

var isSleeping atomic.Int32
var suspendEvents atomic.Int64 // bumped on every suspend and resume
var lastResume atomic.Pointer[time.Time]
var triggers debouncer

// Replaced by fakes in tests
var (
	startUnit = StartSystemdUserUnit
	stopUnit  = StopSystemdUserUnit
)
var allTargets = []string{"lock.target", "unlock.target", "sleep.target", "wake.target"}

const (
	cooldown       = 2 * time.Second
	resumeCooldown = 3 * time.Second
)

const login1Dest = "org.freedesktop.login1"

const (
	infoPrefix  = "<6>[OK]"
	warnPrefix  = "<4>[!]"
	errorPrefix = "<3>[ERROR]"
)

// debouncer suppresses repeats of the same target within the cooldown.
// A different target (e.g. unlock right after lock) is always let through.
type debouncer struct {
	mu     sync.Mutex
	target string
	at     time.Time
}

func (d *debouncer) allow(target string, now time.Time) bool {
	d.mu.Lock()
	defer d.mu.Unlock()

	if target == d.target && now.Sub(d.at) < cooldown {
		return false
	}

	d.target, d.at = target, now
	return true
}

// markResume and inResumeCooldown are safe to call from different goroutines.
func markResume() {
	now := time.Now()
	lastResume.Store(&now)
}

func inResumeCooldown() bool {
	t := lastResume.Load()
	return t != nil && time.Since(*t) < resumeCooldown
}

func formatLog(prefix string, message string, args ...interface{}) string {
	return prefix + " " + fmt.Sprintf(message, args...)
}

func parseLockedHint(body []interface{}) (locked bool, ok bool) {
	if len(body) < 2 {
		return false, false
	}

	props, ok := body[1].(map[string]dbus.Variant)
	if !ok {
		return false, false
	}

	variant, exists := props["LockedHint"]
	if !exists {
		return false, false
	}

	locked, ok = variant.Value().(bool)
	return locked, ok
}

func isActiveGraphical(sessionType string, active bool) bool {
	return active && (sessionType == "wayland" || sessionType == "x11")
}

func info(message string, args ...interface{}) {
	fmt.Fprintln(os.Stdout, formatLog(infoPrefix, message, args...))
}

func warn(message string, args ...interface{}) {
	fmt.Fprintln(os.Stdout, formatLog(warnPrefix, message, args...))
}

func errorLog(message string, args ...interface{}) {
	fmt.Fprintln(os.Stderr, formatLog(errorPrefix, message, args...))
}

func fatal(message string, args ...interface{}) {
	errorLog(message, args...)
	os.Exit(1)
}

func SafeTrigger(target string) error {
	if !triggers.allow(target, time.Now()) {
		info("Debouncing: %s suppressed (repeated too soon)", target)
		return nil
	}

	return TriggerExclusive(target)
}

func TriggerExclusive(targetToStart string) error {
	info("Exclusive Trigger: Starting %s and stopping others", targetToStart)

	// Stop all others while the requested target starts
	var wg sync.WaitGroup
	defer wg.Wait()

	for _, t := range allTargets {
		if t != targetToStart {
			wg.Add(1)
			go func(unit string) {
				defer wg.Done()
				if err := stopUnit(unit); err != nil {
					errorLog("Failed to stop %s: %v", unit, err)
				}
			}(t)
		}
	}

	return startUnit(targetToStart)
}

func StartSystemdUserUnit(unitName string) error {
	conn, err := systemd.NewUserConnectionContext(context.Background())
	if err != nil {
		return fmt.Errorf("D-Bus connection failed: %v", err)
	}
	defer conn.Close()

	ch := make(chan string, 1)

	_, err = conn.StartUnitContext(context.Background(), unitName, "replace", ch)
	if err != nil {
		return fmt.Errorf("failed to start %s: %v", unitName, err)
	}

	result := <-ch
	if result == "done" {
		info("Started systemd unit: %s", unitName)
		return nil
	}

	return fmt.Errorf("failed to start unit %s: %v", unitName, result)
}

func StopSystemdUserUnit(unitName string) error {
	conn, err := systemd.NewUserConnectionContext(context.Background())
	if err != nil {
		return fmt.Errorf("D-Bus connection failed: %v", err)
	}
	defer conn.Close()

	ch := make(chan string, 1)
	_, err = conn.StopUnitContext(context.Background(), unitName, "replace", ch)
	if err != nil {
		return fmt.Errorf("failed to stop %s: %v", unitName, err)
	}

	result := <-ch
	if result == "done" {
		return nil
	}
	return fmt.Errorf("failed to stop unit %s: %v", unitName, result)
}

func ListenForSleep(triggerSleep bool, triggerWake bool) {
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		fatal("Could not connect to the system D-Bus: %v", err)
	}

	// Match signal for PrepareForSleep
	err = conn.AddMatchSignal(
		dbus.WithMatchObjectPath("/org/freedesktop/login1"),
		dbus.WithMatchInterface("org.freedesktop.login1.Manager"),
		dbus.WithMatchMember("PrepareForSleep"),
	)
	if err != nil {
		fatal("Failed to listen for sleep signals: %v", err)
	}

	c := make(chan *dbus.Signal, 10)
	conn.Signal(c)
	logind, _ := login1.New()

	go func() {
		for {
			lock, _ := logind.Inhibit("sleep", "systemd-lock-handler", "Filter lock events", "delay")
			release := func() { lock.Close() }

			if err := handleSleepCycle(c, triggerSleep, triggerWake, SafeTrigger, release); err != nil {
				errorLog("Sleep Handler: Stopped: %v", err)
				return
			}
		}
	}()
}

// handleSleepCycle processes one suspend/resume cycle. release drops the sleep
// inhibitor and is called exactly once.
func handleSleepCycle(c <-chan *dbus.Signal, doSleep, doWake bool, trigger func(string) error, release func()) error {
	// SLEEP PHASE
	if err := waitPrepareForSleep(c, true); err != nil {
		release()
		return err
	}
	suspendEvents.Add(1)

	if doSleep {
		isSleeping.Store(1)
		info("Action: Suspending")
		if err := trigger("sleep.target"); err != nil {
			errorLog("Sleep Handler: Failed to trigger sleep: %v", err)
		}
	}

	release()

	// WAKE PHASE
	defer isSleeping.Store(0)

	if err := waitPrepareForSleep(c, false); err != nil {
		return err
	}
	suspendEvents.Add(1)

	if doWake {
		info("Action: Resuming")
		markResume()
		if err := trigger("wake.target"); err != nil {
			errorLog("Sleep Handler: Failed to trigger exclusive wake: %v", err)
		}
	}

	info("Internal state: READY")
	return nil
}

func waitPrepareForSleep(c <-chan *dbus.Signal, want bool) error {
	for s := range c {
		if len(s.Body) == 0 {
			return fmt.Errorf("empty signal arguments: %v", s)
		}

		got, ok := s.Body[0].(bool)
		if !ok {
			return fmt.Errorf("active argument not a bool: %v", s.Body[0])
		}

		if got == want {
			return nil
		}

		warn("Received PrepareForSleep(%v) but waiting for %v. Skipping...", got, want)
	}
	return fmt.Errorf("signal channel closed")
}

// lockMonitor turns LockedHint changes into targets.
type lockMonitor struct {
	locked       bool
	doLock       bool
	doUnlock     bool
	strictUnlock bool
	lockedAt     int64 // suspendEvents when last locked, -1 if that lock was ignored
}

// next records the new state, even when the event is ignored, and returns the
// target to trigger, or "" for none.
func (m *lockMonitor) next(locked, sleeping, coolingDown bool, suspends int64) string {
	if locked == m.locked {
		return ""
	}
	m.locked = locked

	if locked {
		m.lockedAt = suspends
		if sleeping || coolingDown {
			m.lockedAt = -1
		}
	}

	switch {
	case sleeping:
		info("Monitor: Ignoring LockedHint (System state is BUSY)")
	case coolingDown:
		info("Monitor: Ignoring LockedHint (Within resume cooldown)")
	case locked && m.doLock:
		return "lock.target"
	case !locked && m.strictUnlock && m.lockedAt != suspends:
		info("Monitor: Ignoring unlock (Suspend/resume since the screen locked)")
	case !locked && m.doUnlock:
		return "unlock.target"
	}
	return ""
}

func StartUnifiedMonitor(sessionPath dbus.ObjectPath, doLock, doUnlock, strictUnlock bool) {
	go func() {
		conn, err := dbus.ConnectSystemBus()
		if err != nil {
			errorLog("Session Monitor: D-Bus Connect Error: %v", err)
			return
		}
		defer conn.Close()

		err = conn.AddMatchSignal(
			dbus.WithMatchObjectPath(sessionPath),
			dbus.WithMatchInterface("org.freedesktop.DBus.Properties"),
			dbus.WithMatchMember("PropertiesChanged"),
		)
		if err != nil {
			errorLog("Session Monitor: Failed to add match rule: %v", err)
			return
		}

		c := make(chan *dbus.Signal, 10)
		conn.Signal(c)

		monitor := lockMonitor{doLock: doLock, doUnlock: doUnlock, strictUnlock: strictUnlock}
		variant, err := conn.Object(login1Dest, sessionPath).GetProperty("org.freedesktop.login1.Session.LockedHint")
		if err == nil {
			monitor.locked, _ = variant.Value().(bool)
		}

		info("Session Monitor: Watching LockedHint for %s", sessionPath)

		for v := range c {
			isLocked, ok := parseLockedHint(v.Body)
			if !ok {
				continue
			}

			target := monitor.next(isLocked, isSleeping.Load() == 1, inResumeCooldown(), suspendEvents.Load())
			if target == "" {
				continue
			}

			info("Action: Triggering %s", target)
			if err := SafeTrigger(target); err != nil {
				errorLog("Monitor: Failed to trigger %s: %v", target, err)
			}
		}
	}()
}

// findSession returns the user's first active graphical session and its type.
func findSession(sessions [][]interface{}, username string, props func(dbus.ObjectPath) (string, bool, error)) (dbus.ObjectPath, string) {
	for _, s := range sessions {
		if len(s) < 5 {
			continue
		}

		name, _ := s[2].(string)
		path, _ := s[4].(dbus.ObjectPath)
		if name != username {
			continue
		}

		sType, active, err := props(path)
		if err != nil {
			continue
		}

		if isActiveGraphical(sType, active) {
			return path, sType
		}
	}
	return "", ""
}

func GetActiveGraphicalSession(u *user.User) dbus.ObjectPath {
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		errorLog("Session Finder: D-Bus Connect Error: %v", err)
		return ""
	}
	defer conn.Close()

	var sessions [][]interface{}
	err = conn.Object(login1Dest, "/org/freedesktop/login1").Call(
		"org.freedesktop.login1.Manager.ListSessions", 0,
	).Store(&sessions)

	if err != nil {
		errorLog("Session Finder: ListSessions call failed: %v", err)
		return ""
	}

	path, sType := findSession(sessions, u.Username, func(p dbus.ObjectPath) (string, bool, error) {
		obj := conn.Object(login1Dest, p)

		vType, err := obj.GetProperty("org.freedesktop.login1.Session.Type")
		if err != nil {
			return "", false, err
		}

		vActive, err := obj.GetProperty("org.freedesktop.login1.Session.Active")
		if err != nil {
			return "", false, err
		}

		sType, _ := vType.Value().(string)
		active, _ := vActive.Value().(bool)
		return sType, active, nil
	})

	if path == "" {
		warn("Session Finder: No active graphical session found for user %s", u.Username)
		return ""
	}

	info("Session Finder: Found active %s session for %s", sType, u.Username)
	return path
}

func main() {
	handleSleep := flag.Bool("sleep", true, "User-level suspend detection (sleep.target)")
	handleWake := flag.Bool("wake", true, "User-level resume detection (wake.target)")
	handleLock := flag.Bool("lock", true, "Lock detection (lock.target)")
	handleUnlock := flag.Bool("unlock", true, "Unlock detection (unlock.target)")
	strictUnlock := flag.Bool("strict-unlock", true, "Skip unlock.target for the unlock that follows a suspend/resume")

	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage of %s:\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "Listens for logind events to trigger systemd user targets.\n\n")
		fmt.Fprintln(os.Stderr, "Options:")
		flag.PrintDefaults()
	}
	flag.Parse()

	// Ignore LockedHint changes during the first few seconds after startup
	markResume()

	configs := []struct {
		name         string
		current      bool
		defaultValue bool
	}{
		{"Sleep detection", *handleSleep, true},
		{"Wake detection", *handleWake, true},
		{"Lock detection", *handleLock, true},
		{"Unlock detection", *handleUnlock, true},
		{"Strict unlock", *strictUnlock, true},
	}

	for _, cfg := range configs {
		status := "disabled"
		if cfg.current {
			status = "enabled"
		}

		if cfg.current != cfg.defaultValue {
			warn("%s is %s (Non-default).", cfg.name, status)
		} else {
			info("%s is %s.", cfg.name, status)
		}
	}

	currUser, err := user.Current()
	if err != nil {
		fatal("Failed to get username: %v", err)
	}

	sessionPath := GetActiveGraphicalSession(currUser)
	if sessionPath == "" {
		fatal("No active graphical session found for user %s", currUser.Username)
	}

	// Strict unlock needs to see suspends even if both targets are disabled
	if *handleSleep || *handleWake || *strictUnlock {
		ListenForSleep(*handleSleep, *handleWake)
	}

	if *handleLock || *handleUnlock {
		StartUnifiedMonitor(sessionPath, *handleLock, *handleUnlock, *strictUnlock)
	}

	info("Initialization complete. Running for user: %s", currUser.Username)

	sent, err := daemon.SdNotify(true, daemon.SdNotifyReady)
	if err != nil {
		errorLog("Error calling sd_notify: %v", err)
	} else if !sent {
		warn("Note: sd_notify not sent (likely not running under systemd Type=notify)")
	}

	select {}
}
