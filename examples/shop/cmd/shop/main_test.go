package main

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// patience bounds every wait of these tests. Nothing here sleeps: the tests wait for what the
// program prints and for its end.
const patience = 60 * time.Second

// build compiles the program the way a user does.
func build(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "shop")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	// go test puts the go command of this toolchain first in PATH
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

// buffer is a bytes.Buffer that the process and the test may use at the same time.
type buffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// The program as a user runs it: one process seeds an order and then serves; a signal stops the
// service and releases what the application acquired, and the process ends with status 0.
func TestSeedServeAndSignal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the test stops the process with a signal")
	}
	bin := build(t)
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) { seedServeAndSignal(t, bin, sig) })
	}
}

func seedServeAndSignal(t *testing.T, bin string, sig os.Signal) {
	cmd := exec.Command(bin, "-u", "repo:prod", ":seed", "alice:100", ":api", "--listen=127.0.0.1:0")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var log buffer
	cmd.Stderr = &log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	exited := false
	defer func() {
		if !exited {
			cmd.Process.Kill()
			<-ended
		}
	}()

	// what the roles print: the receipt of the task, then the address of the service
	lines := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
		ended <- cmd.Wait() // after the pipe is read to its end
	}()
	next := func() string {
		t.Helper()
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatalf("the program ended early:\n%s", log.String())
			}
			return line
		case <-time.After(patience):
			t.Fatalf("the program printed nothing for %v:\n%s", patience, log.String())
			return ""
		}
	}
	if line := next(); line != "order seed-1 for alice: 100 paid (recorded-1) at 2026-12-06T12:00:00Z" {
		t.Fatalf("the first line: %q", line)
	}
	address := next()
	base, ok := strings.CutPrefix(address, "listening on ")
	if !ok {
		t.Fatalf("the second line: %q", address)
	}

	client := &http.Client{Timeout: patience}
	call := func(method, path string, form url.Values) (int, string) {
		t.Helper()
		req, err := http.NewRequest(method, base+path, strings.NewReader(form.Encode()))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v\n%s", method, path, err, log.String())
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
	order := func(id, customer, amount string) (int, string) {
		t.Helper()
		return call(http.MethodPost, "/orders", url.Values{"id": {id}, "customer": {customer}, "amount": {amount}})
	}
	if status, body := order("o-1", "carol", "300"); status != http.StatusOK || body != "order o-1 for carol: 300 paid (recorded-2) at 2026-12-06T12:00:00Z\n" {
		t.Errorf("a new order: %d %q", status, body)
	}
	// the task and the service use one repository: the service knows the order that the task placed
	if status, body := order("seed-1", "alice", "100"); status != http.StatusConflict || !strings.Contains(body, "order seed-1 exists already") {
		t.Errorf("the seeded order again: %d %q", status, body)
	}
	// refused before it reaches the application: it does not count as a request
	if status, _ := order("x", "", ""); status != http.StatusBadRequest {
		t.Errorf("an order without a customer: %d", status)
	}
	if status, body := call(http.MethodGet, "/health", nil); status != http.StatusOK || body != "data directory: ok\nrepository: ok\n" {
		t.Errorf("health: %d %q", status, body)
	}
	dir := regexp.MustCompile(`msg="data directory created" app=shop dir=(\S+)`).FindStringSubmatch(log.String())
	if dir == nil {
		t.Fatalf("no data directory in the log:\n%s", log.String())
	}
	if _, err := os.Stat(filepath.Join(dir[1], "seed-1.json")); err != nil {
		t.Errorf("the seeded order is not in the data directory: %v", err)
	}

	if err := cmd.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-ended:
		exited = true
		if err != nil {
			t.Fatalf("the program ended with %v:\n%s", err, log.String())
		}
	case <-time.After(patience):
		t.Fatalf("the program did not end within %v of the signal:\n%s", patience, log.String())
	}

	// the service was stopped first, then what the application acquired was released
	text := log.String()
	at := -1
	for _, msg := range []string{
		`msg="Waiting for termination..."`, `msg="Termination requested"`, `msg="the API stops" app=shop requests=2`,
		`msg="Role stopped" role=api`, `msg="data directory removed"`, `msg="Application finished"`,
	} {
		i := strings.Index(text, msg)
		if i < at || i < 0 {
			t.Fatalf("%q is missing or out of order in the log:\n%s", msg, text)
		}
		at = i
	}
	if _, err := os.Stat(dir[1]); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the data directory %s was not removed: %v", dir[1], err)
	}
}

// A command line that the program does not accept ends it with status 1 and the reason.
func TestExitStatus(t *testing.T) {
	bin := build(t)
	run := func(args ...string) (stdout, stderr string, status int) {
		t.Helper()
		var out, errs bytes.Buffer
		cmd := exec.Command(bin, args...)
		cmd.Stdout, cmd.Stderr = &out, &errs
		err := cmd.Run()
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			t.Fatal(err)
		}
		return out.String(), errs.String(), cmd.ProcessState.ExitCode()
	}

	if out, log, status := run(":nope"); status != 1 || out != "" || !strings.Contains(log, "unknown roles: nope\n\nAvailable roles:\n") || !strings.Contains(log, "[ ] seed, task *shop.Seed, defined at shop/launcher.go:") {
		t.Errorf("an unknown role: status %d\n%s\n%s", status, out, log)
	}
	if out, log, status := run(":seed", "alice"); status != 1 || out != "" || !strings.Contains(log, `the task :seed failed: "alice" is not an order`) {
		t.Errorf("a task that fails: status %d\n%s\n%s", status, out, log)
	}
	if out, log, status := run("-ll", "error", ":health"); status != 0 || out != "repository: ok\n" || log != "" {
		t.Errorf("a task that succeeds, with a quiet log: status %d\n%q\n%q", status, out, log)
	}
	if out, _, status := run("-lf", "json", ":help"); status != 0 || !strings.HasPrefix(out, "shop example\n") {
		t.Errorf("the help: status %d\n%s", status, out)
	}
}
