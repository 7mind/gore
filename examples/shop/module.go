package shop

import (
	"context"
	"io"
	"log/slog"
	"net/http"

	"github.com/7mind/gore"
)

// The axes of the application. The types of the choices keep the choices of one axis out of
// another: World.Is(RepoProd) does not compile.
type (
	RepoKind  string
	WorldKind string
	SceneKind string
)

const (
	RepoProd  RepoKind = "prod"
	RepoDummy RepoKind = "dummy"

	WorldReal WorldKind = "real"
	WorldMock WorldKind = "mock"

	SceneManaged  SceneKind = "managed"
	SceneProvided SceneKind = "provided"
)

var (
	Repo  = distage.DefineAxis("repo", RepoProd, RepoDummy)
	World = distage.DefineAxis("world", WorldReal, WorldMock)
	Scene = distage.DefineAxis("scene", SceneManaged, SceneProvided)
)

// Server is the root of the application: it handles requests and reports health.
type Server struct {
	handle distage.Subcontext[*OrderHandler]
	checks []HealthCheck
}

func NewServer(handle distage.Subcontext[*OrderHandler], checks []HealthCheck) *Server {
	return &Server{handle: handle, checks: checks}
}

// Handle places the order of a request. Everything that belongs to the request is made for it
// and released when it is done.
func (s *Server) Handle(ctx context.Context, req Request) (Receipt, error) {
	var receipt Receipt
	err := s.handle.Run(ctx, func(h *OrderHandler) (err error) {
		receipt, err = h.Handle(ctx)
		return err
	}, distage.Local(req))
	return receipt, err
}

// Health runs the health checks that this assembly of the application has.
func (s *Server) Health(ctx context.Context) map[string]error {
	out := map[string]error{}
	for _, c := range s.checks {
		out[c.Name] = c.Check(ctx)
	}
	return out
}

// Storage binds the repository of orders.
var Storage = distage.ModuleOf(
	distage.Make[OrderRepository]().Tagged(Repo.Is(RepoDummy)).From(NewMemoryRepository),
	distage.Make[OrderRepository]().Tagged(Repo.Is(RepoProd)).From(NewFileRepository),

	// The file repository needs a directory. Either the application looks after one itself, or it
	// is told where one is. Under repo:dummy nobody asks for a directory, and neither binding runs.
	distage.Make[DataDir]().Tagged(Scene.Is(SceneManaged)).FromResource(NewTempDataDir),
	distage.Make[DataDir]().Tagged(Scene.Is(SceneProvided)).From(distage.FnE1(ExistingDataDir).AnnotateArg(0, "data-dir")),
)

// Payments binds the payment gateway.
var Payments = distage.ModuleOf(
	distage.Make[*HTTPGateway]().From(NewHTTPGateway),
	distage.Make[PaymentGateway]().Tagged(World.Is(WorldReal)).Using(distage.KeyOf[*HTTPGateway]()),
	distage.Make[*http.Client]().FromValue(http.DefaultClient),

	distage.Make[*RecordingGateway]().From(NewRecordingGateway),
	distage.Make[PaymentGateway]().Tagged(World.Is(WorldMock)).Using(distage.KeyOf[*RecordingGateway]()),
)

// Requests is the module of one request: what is bound here is made anew for every request.
// The request itself is supplied by whoever handles it; the service comes from the application.
var Requests = distage.ModuleOf(
	distage.Make[RequestLog]().From(NewRequestLog),
	distage.Make[*OrderHandler]().From(NewOrderHandler),
)

// Logging binds the logger of the application where nothing else provides one. Under the role
// launcher (launcher.go) the logger is the launcher's, set up from its command line.
var Logging = distage.ModuleOf(
	distage.Make[*slog.Logger]().From(func(out io.Writer) *slog.Logger {
		return slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{ReplaceAttr: dropTime}))
	}),
)

// App is the whole application, with a logger of its own.
var App = distage.ModuleOf(Core, Logging)

// Core is the application without its logger.
var Core = distage.ModuleOf(
	Storage,
	Payments,

	// a default, and a binding that is more specific where the world is mocked
	distage.Make[Clock]().FromValue(SystemClock{}),
	distage.Make[Clock]().Tagged(World.Is(WorldMock)).Using(distage.KeyOf[FixedClock]()),

	// whichever logger there is, what the application logs is marked as its own
	distage.Modify[*slog.Logger]().By(func(log *slog.Logger) *slog.Logger { return log.With("app", "shop") }),

	distage.Make[ReceiptPrinter]().From(distage.Factory[ReceiptPrinter](NewReceipt)),
	distage.Make[*OrderService]().From(distage.Fn3(NewOrderService)),

	// which checks there are depends on how the application is assembled
	distage.Many[HealthCheck]().
		Add(RepositoryCheck).
		Add(DataDirCheck).Tagged(Repo.Is(RepoProd)).
		Add(PaymentsCheck).Tagged(World.Is(WorldReal)),

	distage.MakeSubcontext[*OrderHandler](Requests).LocalDependency(distage.KeyOf[Request]()),
	distage.Make[*Server]().From(NewServer),
)

// Settings are the values that the surroundings of the application supply. Which of them are
// needed depends on the activation.
var Settings = []distage.Key{
	distage.KeyOf[io.Writer](),               // where the log goes
	distage.NamedKey[string]("payments-url"), // world:real
	distage.NamedKey[string]("data-dir"),     // repo:prod with scene:provided
	distage.KeyOf[FixedClock](),              // world:mock
}

// dropTime keeps the time out of the log, so that the output of the example is the same every
// time.
func dropTime(_ []string, a slog.Attr) slog.Attr {
	if a.Key == slog.TimeKey {
		return slog.Attr{}
	}
	return a
}
