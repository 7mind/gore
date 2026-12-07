package shop

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	distage "github.com/7mind/gore"
	"github.com/7mind/gore/cli"
	"github.com/7mind/gore/roles"
)

// This file makes the shop a role application: one program with several entrypoints, of which
// every launch runs those that its command line names.
//
//	shop :help
//	shop :seed alice:100 bob:200                  place two orders and end
//	shop :api --listen=127.0.0.1:8080             serve orders until interrupted
//	shop -u repo:prod :seed alice:100 :api        seed, then serve; both use one repository
//	shop -u world:real --payments-url=http://pay.internal :health

// ---- options of the application ----

var (
	appOptions  = cli.NewParserDef()
	dataDirOpt  = appOptions.Arg("data-dir", "d", "the data directory, with -u scene:provided", "<dir>")
	paymentsOpt = appOptions.Arg("payments-url", "p", "the payment service, with -u world:real", "<url>")
)

// option makes a component of an option of the application: its value on the command line, or the
// empty string.
func option(def cli.ArgDef) func(cli.RoleAppArgs) string {
	return func(args cli.RoleAppArgs) string {
		v, _ := args.GlobalParameters.FindValue(def)
		return v.Value
	}
}

// ---- the role :api ----

var (
	apiOptions = cli.NewParserDef()
	listenOpt  = apiOptions.Arg("listen", "l", "the address to listen on (127.0.0.1:8080 by default)", "<host:port>")

	// APIRole serves orders over HTTP.
	APIRole = roles.Descriptor{
		ID:      "api",
		Doc:     "serve orders over HTTP until the application is stopped",
		Notes:   "POST /orders with id, customer and amount places an order; GET /health reports the health checks",
		Options: apiOptions,
	}
)

// API is the service behind the role :api.
type API struct {
	server   *Server
	log      *slog.Logger
	out      roles.Output
	requests atomic.Int64
}

func NewAPI(server *Server, log *slog.Logger, out roles.Output) *API {
	return &API{server: server, log: log, out: out}
}

// Start listens and serves in the background. The function it returns stops accepting requests
// and waits for those in flight.
func (a *API) Start(_ context.Context, args cli.EntrypointArgs) (distage.Release, error) {
	addr := "127.0.0.1:8080"
	if v, ok := args.FindValue(listenOpt); ok {
		addr = v.Value
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	srv := &http.Server{Handler: a.handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			a.log.Error("the API stopped serving", "error", err.Error())
		}
	}()
	// the address is what the role was asked for, so it goes to the output and not to the log
	fmt.Fprintf(a.out, "listening on http://%s\n", listener.Addr())
	return func(ctx context.Context) error {
		a.log.Info("the API stops", "requests", a.requests.Load())
		return srv.Shutdown(ctx)
	}, nil
}

func (a *API) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /orders", func(w http.ResponseWriter, r *http.Request) {
		id, customer := r.FormValue("id"), r.FormValue("customer")
		amount, err := strconv.Atoi(r.FormValue("amount"))
		if err != nil || id == "" || customer == "" {
			http.Error(w, "an order needs id, customer and amount", http.StatusBadRequest)
			return
		}
		req := Request{ID: fmt.Sprintf("req-%d", a.requests.Add(1)), Order: Order{ID: id, Customer: customer, Amount: amount}}
		receipt, err := a.server.Handle(r.Context(), req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		fmt.Fprintln(w, receipt)
	})
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		report, healthy := healthReport(a.server.Health(r.Context()))
		if !healthy {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		fmt.Fprint(w, report)
	})
	return mux
}

// healthReport renders the results of the health checks, one per line, sorted by name.
func healthReport(results map[string]error) (report string, healthy bool) {
	names := make([]string, 0, len(results))
	for name := range results {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	healthy = true
	for _, name := range names {
		if err := results[name]; err != nil {
			healthy = false
			fmt.Fprintf(&b, "%s: %v\n", name, err)
		} else {
			fmt.Fprintf(&b, "%s: ok\n", name)
		}
	}
	return b.String(), healthy
}

// ---- the role :seed ----

var (
	seedOptions = cli.NewParserDef()
	prefixOpt   = seedOptions.Arg("prefix", "p", `the prefix of the order identifiers ("seed" by default)`, "<text>")

	// SeedRole places the orders that its arguments describe.
	SeedRole = roles.Descriptor{
		ID:       "seed",
		Doc:      "place the orders given as customer:amount",
		Options:  seedOptions,
		FreeArgs: true,
	}
)

// Seed is the task behind the role :seed. It needs the order service and nothing of the API.
type Seed struct {
	service *OrderService
	out     roles.Output
}

func NewSeed(service *OrderService, out roles.Output) *Seed { return &Seed{service: service, out: out} }

func (s *Seed) Start(ctx context.Context, args cli.EntrypointArgs) error {
	prefix := "seed"
	if v, ok := args.FindValue(prefixOpt); ok {
		prefix = v.Value
	}
	for i, arg := range args.FreeArgs {
		customer, amountText, _ := strings.Cut(arg, ":")
		amount, err := strconv.Atoi(amountText)
		if err != nil || customer == "" {
			return fmt.Errorf("%q is not an order: customer:amount expected", arg)
		}
		receipt, err := s.service.Place(ctx, Order{ID: fmt.Sprintf("%s-%d", prefix, i+1), Customer: customer, Amount: amount})
		if err != nil {
			return err
		}
		fmt.Fprintln(s.out, receipt)
	}
	return nil
}

// ---- the role :health ----

// HealthRole runs the health checks once.
var HealthRole = roles.Descriptor{ID: "health", Doc: "run the health checks of this assembly once and fail if one fails"}

// Health is the task behind the role :health.
type Health struct {
	checks []HealthCheck
	out    roles.Output
}

func NewHealth(checks []HealthCheck, out roles.Output) *Health {
	return &Health{checks: checks, out: out}
}

func (h *Health) Start(ctx context.Context, _ cli.EntrypointArgs) error {
	results := map[string]error{}
	for _, c := range h.checks {
		results[c.Name] = c.Check(ctx)
	}
	report, healthy := healthReport(results)
	fmt.Fprint(h.out, report)
	if !healthy {
		return errors.New("the application is not healthy")
	}
	return nil
}

// ---- the application ----

// Roles binds the roles of the shop and what they read from the command line.
var Roles = distage.ModuleOf(
	roles.MakeService[*API](APIRole).From(NewAPI),
	roles.MakeTask[*Seed](SeedRole).From(NewSeed),
	roles.MakeTask[*Health](HealthRole).From(NewHealth),

	// the settings of the application are options of its command line
	distage.Make[string]().Named("data-dir").From(option(dataDirOpt)),
	distage.Make[string]().Named("payments-url").From(option(paymentsOpt)),
	// the mocked world has a clock that stands still
	distage.Make[FixedClock]().FromValue(FixedClock(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))),
)

// Launcher is the shop as a role application. Without -u it keeps orders in memory, records
// payments instead of making them, and would look after its data directory itself.
var Launcher = roles.App{
	Name:    "shop",
	Version: "example",
	Module:  distage.ModuleOf(Core, Roles, roles.Bundled),
	Options: appOptions,
	DefaultActivation: distage.Activate(
		Repo.Is(RepoDummy),
		World.Is(WorldMock),
		Scene.Is(SceneManaged),
	),
}
