package shop_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/7mind/gore"
	"github.com/7mind/gore/examples/shop"
)

var (
	ctx   = context.Background()
	noon  = shop.FixedClock(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	alice = shop.Request{ID: "req-1", Order: shop.Order{ID: "o-1", Customer: "alice", Amount: 100}}
)

// settings binds what the surroundings give the application in a test.
func settings(log io.Writer, more ...distage.Def) distage.Module {
	return distage.ModuleOf(append([]distage.Def{
		distage.Make[io.Writer]().FromValue(log),
		distage.Make[shop.FixedClock]().FromValue(noon),
	}, more...)...)
}

// Production: orders in files, payments over HTTP, and a data directory that the application
// creates and removes itself.
func TestProductionAssembly(t *testing.T) {
	payments := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/charge":
			fmt.Fprintf(w, "pay-%s-%s", r.FormValue("customer"), r.FormValue("amount"))
		case "/health":
		default:
			http.NotFound(w, r)
		}
	}))
	defer payments.Close()

	var log bytes.Buffer
	module := distage.ModuleOf(shop.App, settings(&log, distage.Make[string]().Named("payments-url").FromValue(payments.URL)))
	activation := distage.Activate(shop.Repo.Is(shop.RepoProd), shop.World.Is(shop.WorldReal), shop.Scene.Is(shop.SceneManaged))

	var dir shop.DataDir
	err := distage.NewInjector().Run(ctx, module, activation, func(server *shop.Server, d shop.DataDir) error {
		dir = d
		receipt, err := server.Handle(ctx, alice)
		if err != nil {
			return err
		}
		if receipt.PaymentID != "pay-alice-100" || time.Since(receipt.At) > time.Minute {
			t.Errorf("receipt = %+v", receipt)
		}
		// the order is in a file while the application runs
		if _, err := os.Stat(filepath.Join(string(dir), "o-1.json")); err != nil {
			t.Errorf("the order was not stored: %v", err)
		}
		// the same order again is refused, by the service that all requests share
		if _, err := server.Handle(ctx, shop.Request{ID: "req-2", Order: alice.Order}); err == nil {
			t.Error("the order was placed twice")
		}
		for name, err := range server.Health(ctx) {
			if err != nil {
				t.Errorf("health check %q: %v", name, err)
			}
		}
		if n := len(server.Health(ctx)); n != 3 {
			t.Errorf("%d health checks, want repository, data directory and payments", n)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// the application created the directory and removed it when it was done
	if _, err := os.Stat(string(dir)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the data directory %s is still there: %v", dir, err)
	}
	for _, line := range []string{
		`msg="data directory created" app=shop dir=`,
		`msg="order placed" app=shop request=req-1 order=o-1 payment=pay-alice-100`,
		`msg="order refused" app=shop request=req-2 order=o-1`,
		`msg="data directory removed" app=shop dir=`,
	} {
		if !strings.Contains(log.String(), line) {
			t.Errorf("the log lacks %q:\n%s", line, log.String())
		}
	}
}

// Integration test: the real repository against a directory that the test provides, and no
// payments.
func TestIntegrationAssembly(t *testing.T) {
	dir := t.TempDir()
	module := distage.ModuleOf(shop.App, settings(io.Discard, distage.Make[string]().Named("data-dir").FromValue(dir)))
	activation := distage.Activate(shop.Repo.Is(shop.RepoProd), shop.World.Is(shop.WorldMock), shop.Scene.Is(shop.SceneProvided))

	err := distage.NewInjector().Run(ctx, module, activation, func(server *shop.Server, payments *shop.RecordingGateway) error {
		receipt, err := server.Handle(ctx, alice)
		if err != nil {
			return err
		}
		if receipt.At != time.Time(noon) || receipt.PaymentID != "recorded-1" || strings.Join(payments.Charges, ",") != "alice:100" {
			t.Errorf("receipt = %+v, charges = %v", receipt, payments.Charges)
		}
		if n := len(server.Health(ctx)); n != 2 {
			t.Errorf("%d health checks, want repository and data directory", n)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// the directory is not the application's: it stays, with the order in it
	if _, err := os.Stat(filepath.Join(dir, "o-1.json")); err != nil {
		t.Errorf("the order is gone: %v", err)
	}
	// a directory that does not exist is refused when the application starts
	missing := distage.ModuleOf(shop.App, settings(io.Discard, distage.Make[string]().Named("data-dir").FromValue(filepath.Join(dir, "nowhere"))))
	var pe *distage.ProvisioningError
	if err := distage.NewInjector().Run(ctx, missing, activation, func(*shop.Server) {}); !errors.As(err, &pe) || pe.Key != distage.KeyOf[shop.DataDir]() {
		t.Errorf("err = %v", err)
	}
}

// Unit test: nothing outside the process. The scene is left open, because without the file
// repository nothing depends on it.
func TestUnitAssembly(t *testing.T) {
	module := distage.ModuleOf(shop.App, settings(io.Discard))
	activation := distage.Activate(shop.Repo.Is(shop.RepoDummy), shop.World.Is(shop.WorldMock))
	inj := distage.NewInjector()

	plan, err := inj.Plan(module, activation, distage.KeyOf[*shop.Server]())
	if err != nil {
		t.Fatal(err)
	}
	// only what this assembly needs is in the plan
	for _, absent := range []distage.Key{distage.KeyOf[shop.DataDir](), distage.KeyOf[*shop.HTTPGateway](), distage.KeyOf[*http.Client]()} {
		if _, ok := plan.Step(absent); ok {
			t.Errorf("%s is in the plan:\n%s", absent, plan)
		}
	}
	loc, err := inj.Produce(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	defer loc.Close(ctx)
	server, err := distage.Get[*shop.Server](loc)
	if err != nil {
		t.Fatal(err)
	}
	if receipt, err := server.Handle(ctx, alice); err != nil || receipt.String() != "order o-1 for alice: 100 paid (recorded-1) at 2026-12-06T12:00:00Z" {
		t.Errorf("receipt = %v, err = %v", receipt, err)
	}
	if health := server.Health(ctx); len(health) != 1 || health["repository"] != nil {
		t.Errorf("health = %v", health)
	}

	// which repository to use cannot be left open: the plan would depend on it
	_, err = inj.Plan(module, distage.Activate(shop.World.Is(shop.WorldMock)), distage.KeyOf[*shop.Server]())
	var pe *distage.PlanningError
	if !errors.As(err, &pe) || pe.Issues[0].Kind != distage.ConflictingBindings || pe.Issues[0].Key != distage.KeyOf[shop.OrderRepository]() {
		t.Errorf("err = %v", err)
	}
}

// The application is valid under every activation, given the settings. This is the test that
// keeps an assembly nobody ran lately from breaking unnoticed.
func TestEveryAssemblyIsValid(t *testing.T) {
	report := distage.NewInjector().Verify(shop.App, distage.Roots(distage.KeyOf[*shop.Server]()), distage.Provided(shop.Settings...))
	if !report.OK() {
		t.Fatal(report)
	}
}

// A mistake that shows under one combination of choices only: the application is no longer told
// how to use a directory that is given to it.
func TestABrokenAssemblyIsFoundWithACounterexample(t *testing.T) {
	broken := shop.App.OverriddenBy(distage.ModuleOf(
		distage.Make[shop.DataDir]().Tagged(shop.Scene.Is(shop.SceneManaged)).FromResource(shop.NewTempDataDir),
	))
	inj := distage.NewInjector()
	root := distage.Roots(distage.KeyOf[*shop.Server]())
	report := inj.Verify(broken, root, distage.Provided(shop.Settings...))
	if report.OK() || len(report.Failures) != 1 {
		t.Fatalf("report:\n%s", report)
	}
	failure := report.Failures[0]
	if failure.Kind != distage.MissingBinding || failure.Key != distage.KeyOf[shop.DataDir]() || failure.Under.String() != "repo:prod, scene:provided" {
		t.Fatalf("failure:\n%s", failure)
	}
	t.Logf("the report:\n%s", report)

	// the counterexample is an activation to reproduce the failure with
	module := distage.ModuleOf(broken, settings(io.Discard,
		distage.Make[string]().Named("data-dir").FromValue(t.TempDir()),
		distage.Make[string]().Named("payments-url").FromValue("http://localhost:0")))
	_, err := inj.Plan(module, failure.Counterexample, distage.KeyOf[*shop.Server]())
	var pe *distage.PlanningError
	if !errors.As(err, &pe) || pe.Issues[0].Key != distage.KeyOf[shop.DataDir]() {
		t.Fatalf("planning under the counterexample %s: %v", failure.Counterexample, err)
	}
	// if that combination is not supported, say so, and the rest is verified
	if r := inj.Verify(broken, root, distage.Provided(shop.Settings...), distage.Exclude(shop.Repo.Is(shop.RepoProd), shop.Scene.Is(shop.SceneProvided))); !r.OK() {
		t.Fatalf("with the combination excluded:\n%s", r)
	}
}

// The example of the package documentation: the application assembled for a unit test.
func Example() {
	module := distage.ModuleOf(shop.App, settings(os.Stdout))
	activation := distage.Activate(shop.Repo.Is(shop.RepoDummy), shop.World.Is(shop.WorldMock))

	err := distage.NewInjector().Run(ctx, module, activation, func(server *shop.Server) error {
		receipt, err := server.Handle(ctx, alice)
		fmt.Println(receipt)
		return err
	})
	if err != nil {
		fmt.Println(err)
	}
	// Output:
	// level=INFO msg="order placed" app=shop request=req-1 order=o-1 payment=recorded-1
	// order o-1 for alice: 100 paid (recorded-1) at 2026-12-06T12:00:00Z
}
