package shop_test

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/7mind/gore/examples/shop"
	"github.com/7mind/gore/roles"
)

// launch runs the shop with a command line and returns what its roles printed and what it logged.
func launch(args ...string) (out, log string, err error) {
	var stdout, stderr bytes.Buffer
	err = shop.Launcher.Run(ctx, args, roles.WithOutput(&stdout, &stderr), roles.ExitImmediately())
	return stdout.String(), stderr.String(), err
}

// Every role of the shop can be assembled under every combination of its three axes. Nothing is
// constructed to find that out.
func TestWiring(t *testing.T) {
	report := shop.Launcher.Check(roles.CheckConfig{})
	if err := report.Err(); err != nil {
		t.Fatal(err)
	}
	if report.Examined == 0 {
		t.Fatal("nothing was examined")
	}
}

func TestSeed(t *testing.T) {
	out, log, err := launch(":seed", "alice:100", "bob:200")
	if err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	want := "order seed-1 for alice: 100 paid (recorded-1) at 2026-12-06T12:00:00Z\n" +
		"order seed-2 for bob: 200 paid (recorded-2) at 2026-12-06T12:00:00Z\n"
	if out != want {
		t.Fatalf("output:\n%s", out)
	}
	// the task needs the order service and nothing of the API
	if strings.Contains(log, "data directory") || !strings.Contains(log, `msg="Task finished" task=seed`) {
		t.Fatalf("log:\n%s", log)
	}

	// an option of the role, and an order that is none
	out, _, err = launch(":seed", "--prefix=demo", "--", "carol:5")
	if err != nil || out != "order demo-1 for carol: 5 paid (recorded-1) at 2026-12-06T12:00:00Z\n" {
		t.Fatalf("output: %q, err: %v", out, err)
	}
	if _, _, err = launch(":seed", "carol"); err == nil || !strings.Contains(err.Error(), `the task :seed failed: "carol" is not an order: customer:amount expected`) {
		t.Fatalf("err = %v", err)
	}
}

// The health checks are those of the assembly that the command line selects.
func TestHealth(t *testing.T) {
	out, log, err := launch(":health")
	if err != nil || out != "repository: ok\n" {
		t.Fatalf("output: %q, err: %v\n%s", out, err, log)
	}

	// production storage: the application makes a data directory, checks it and removes it
	out, log, err = launch("-u", "repo:prod", ":health")
	if err != nil || out != "data directory: ok\nrepository: ok\n" {
		t.Fatalf("output: %q, err: %v", out, err)
	}
	created, removed := strings.Index(log, "data directory created"), strings.Index(log, "data directory removed")
	if created < 0 || removed < created {
		t.Fatalf("log:\n%s", log)
	}

	// the real world: the payment service is an option of the application
	healthy := true
	payments := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !healthy {
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer payments.Close()
	out, _, err = launch("-u", "world:real", "--payments-url="+payments.URL, ":health")
	if err != nil || out != "payments: ok\nrepository: ok\n" {
		t.Fatalf("output: %q, err: %v", out, err)
	}
	healthy = false
	out, _, err = launch("-u", "world:real", "-p", payments.URL, ":health")
	if err == nil || !strings.Contains(err.Error(), "the task :health failed: the application is not healthy") ||
		out != "payments: the payment service answered 500 Internal Server Error\nrepository: ok\n" {
		t.Fatalf("output: %q, err: %v", out, err)
	}
}

// A data directory that the surroundings look after is named on the command line.
func TestProvidedScene(t *testing.T) {
	dir := t.TempDir()
	out, log, err := launch("-u", "repo:prod", "-u", "scene:provided", "--data-dir="+dir, ":seed", "dan:7", ":health")
	if err != nil || out != "order seed-1 for dan: 7 paid (recorded-1) at 2026-12-06T12:00:00Z\ndata directory: ok\nrepository: ok\n" {
		t.Fatalf("output: %q, err: %v\n%s", out, err, log)
	}
	if strings.Contains(log, "data directory created") {
		t.Fatalf("the application made a directory of its own:\n%s", log)
	}
	// the order outlives the application
	out, _, err = launch("-u", "repo:prod", "-u", "scene:provided", "--data-dir="+dir, ":seed", "dan:7")
	if err == nil || !strings.Contains(err.Error(), "order seed-1 exists already") || out != "" {
		t.Fatalf("output: %q, err: %v", out, err)
	}
	// without the option the directory is the empty string, which is none
	if _, _, err = launch("-u", "repo:prod", "-u", "scene:provided", ":health"); err == nil || !strings.Contains(err.Error(), `the data directory "" is not a directory`) {
		t.Fatalf("err = %v", err)
	}
}

// What the command line gets wrong is refused before anything is constructed.
func TestCommandLineMistakes(t *testing.T) {
	for want, args := range map[string][]string{
		"no roles selected to launch":          nil,
		"unknown roles: shop":                  {":shop"},
		`unknown choice "staging" of the axis`: {"-u", "repo:staging", ":health"},
		"the arguments before the first role":  {"--verbose", ":health"},
		"the arguments of the role :health":    {":health", "now"},
		"the arguments of the role :api":       {":api", "--port=1"},
		"the arguments of the role :seed":      {":seed", "--force", "--", "a:1"},
	} {
		out, log, err := launch(args...)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: err = %v", args, err)
		}
		if out != "" || strings.Contains(log, "Planning finished") {
			t.Errorf("%v: something ran:\n%s\n%s", args, out, log)
		}
	}
}

// The help lists the options of the application and the roles with theirs.
func TestHelp(t *testing.T) {
	out, _, err := launch(":help")
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{
		"shop example\n",
		"-d <dir>, --data-dir=<dir>\n        the data directory, with -u scene:provided",
		"  - repo: prod, dummy\n  - scene: managed, provided\n  - world: real, mock\n",
		":api [options]\n\n  serve orders over HTTP until the application is stopped\n",
		"-l <host:port>, --listen=<host:port>",
		":seed [options] <args>\n\n  place the orders given as customer:amount\n",
		":health\n\n  run the health checks of this assembly once and fail if one fails\n",
		":all-tasks <args>", ":all-roles <args>", ":help\n\n  show commandline help\n",
	} {
		if !strings.Contains(out, part) {
			t.Errorf("the help lacks %q:\n%s", part, out)
		}
	}
}

// All tasks at once: each gets the arguments of :all-tasks, and :seed accepts free arguments
// while :health takes none and ignores them.
func TestAllTasks(t *testing.T) {
	out, _, err := launch(":all-tasks", "erin:9")
	if err != nil || out != fmt.Sprint("order seed-1 for erin: 9 paid (recorded-1) at 2026-12-06T12:00:00Z\n", "repository: ok\n") {
		t.Fatalf("output: %q, err: %v", out, err)
	}
}
