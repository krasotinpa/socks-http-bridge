package singleinstance

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Hermetic contention tests: every test uses a private mutex name through
// the same BRIDGE_MUTEX_NAME seam Python's tray.py exposes (issue #28),
// so a live Bridge on the dev machine is never touched.

func privateName(t *testing.T) string {
	t.Helper()
	name := fmt.Sprintf(`Local\SocksHttpBridgeTrayTest-%d-%s`,
		os.Getpid(), strings.ReplaceAll(t.Name(), "/", "-"))
	t.Setenv("BRIDGE_MUTEX_NAME", name)
	return name
}

func TestSecondAcquireInProcessFailsAndReleaseFreesGuard(t *testing.T) {
	privateName(t)
	release, ok, err := Acquire()
	if err != nil || !ok {
		t.Fatalf("first Acquire failed: %v", err)
	}
	if _, ok, err := Acquire(); ok || err != nil {
		t.Fatalf("second Acquire: ok=%v err=%v, want contention (false, nil)", ok, err)
	}
	release() // Exit releases the guard
	release2, ok, err := Acquire()
	if err != nil || !ok {
		t.Fatalf("Acquire after release failed: %v", err)
	}
	release2()
}

// TestHelperProcess is the second tray process: acquire, report, wait for
// the parent's byte on stdin, then exit (releasing the mutex).
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}
	_, ok, err := Acquire()
	if !ok || err != nil {
		fmt.Println("FAILED")
		os.Exit(1)
	}
	fmt.Println("ACQUIRED")
	buf := make([]byte, 1)
	os.Stdin.Read(buf) // blocks until the parent lets us exit
	os.Exit(0)
}

func TestContentionAcrossProcesses(t *testing.T) {
	name := privateName(t)
	cmd := exec.Command(os.Args[0], "-test.run=TestHelperProcess", "--")
	cmd.Env = append(os.Environ(), "GO_WANT_HELPER_PROCESS=1", "BRIDGE_MUTEX_NAME="+name)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { stdin.Close(); cmd.Wait() }()

	line := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		if scanner.Scan() {
			line <- scanner.Text()
		} else {
			line <- ""
		}
	}()
	select {
	case got := <-line:
		if got != "ACQUIRED" {
			t.Fatalf("helper reported %q, want ACQUIRED", got)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("helper did not report in time")
	}

	if _, ok, err := Acquire(); ok || err != nil {
		t.Fatalf("parent acquired the mutex held by the helper process (err=%v)", err)
	}
	stdin.Write([]byte("x")) // let the helper exit
	if err := cmd.Wait(); err != nil {
		t.Fatalf("helper exit: %v", err)
	}
	release, ok, err := Acquire()
	if err != nil || !ok {
		t.Fatalf("guard not released after the helper exited: %v", err)
	}
	release()
}

func TestOutrightFailureIsDistinctFromContention(t *testing.T) {
	// An invalid object name (extra backslash) makes CreateMutexW fail
	// outright: that must surface as an error, not as "another instance".
	t.Setenv("BRIDGE_MUTEX_NAME", `Local\SocksHttpBridgeTrayTest\invalid`)
	release, ok, err := Acquire()
	if ok || release != nil {
		t.Fatal("Acquire succeeded with an invalid mutex name")
	}
	if err == nil {
		t.Fatal("outright CreateMutexW failure reported as plain contention (err=nil)")
	}
}

func TestMutexNameMatchesPythonEdition(t *testing.T) {
	// Cross-edition pin: the guard must stay byte-identical to tray.py's
	// MUTEX_NAME so Python and Go contend on the same session mutex.
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "src", "socks_http_bridge", "tray.py"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`MUTEX_NAME = "([^"]*)"`).FindSubmatch(data)
	if m == nil {
		t.Fatal("MUTEX_NAME literal not found in tray.py")
	}
	pythonName := strings.ReplaceAll(string(m[1]), `\\`, `\`)
	if pythonName != MutexName {
		t.Errorf("Go MutexName %q != Python %q", MutexName, pythonName)
	}
}
