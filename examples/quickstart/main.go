// Command quickstart shows the idea of distage in one file: an application that can be assembled
// in two ways, a check of both, and a run of each.
package main

import (
	"context"
	"fmt"
	"os"

	distage "github.com/7mind/gore"
)

// The application. Its types and constructors do not refer to the library.

type Repository interface{ Describe() string }

type Postgres struct{ dsn string }

type InMemory struct{}

func (p *Postgres) Describe() string { return "postgres at " + p.dsn }
func (*InMemory) Describe() string   { return "memory" }

type Config struct{ DSN string }

// NewPostgres returns the repository and what releases it.
func NewPostgres(cfg Config) (*Postgres, func(), error) {
	fmt.Println("connect to", cfg.DSN)
	return &Postgres{dsn: cfg.DSN}, func() { fmt.Println("disconnect from", cfg.DSN) }, nil
}

func NewInMemory() *InMemory { return &InMemory{} }

type Service struct{ repo Repository }

func NewService(repo Repository) *Service { return &Service{repo: repo} }

func (s *Service) Serve() { fmt.Println("serving from", s.repo.Describe()) }

// The ways to assemble it: one axis with two choices, and a binding of the repository for each.

var Repo = distage.DefineAxis("repo", "prod", "dummy")

var App = distage.ModuleOf(
	distage.Make[Repository]().Tagged(Repo.Is("prod")).FromResource(NewPostgres),
	distage.Make[Repository]().Tagged(Repo.Is("dummy")).From(NewInMemory),
	distage.Make[*Service]().From(NewService),
)

func main() {
	ctx := context.Background()
	injector := distage.NewInjector()
	service := distage.Roots(distage.KeyOf[*Service]())

	// App has a mistake that shows only in production: nothing binds Config. Verification finds
	// it without connecting to anything.
	fmt.Println(injector.Verify(App, service))

	fixed := distage.ModuleOf(App, distage.Make[Config]().FromValue(Config{DSN: "db.internal/shop"}))
	fmt.Println(injector.Verify(fixed, service))

	// Run plans what the function needs, constructs it, calls the function and releases
	// everything. The in-memory assembly never touches Config or Postgres.
	for _, repo := range []string{"dummy", "prod"} {
		err := injector.Run(ctx, fixed, distage.Activate(Repo.Is(repo)), func(s *Service) { s.Serve() })
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
}
