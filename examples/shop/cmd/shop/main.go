// Command shop runs the example application once: it takes two orders and prints the receipts.
//
//	go run ./examples/shop/cmd/shop                       # orders in memory, payments recorded
//	go run ./examples/shop/cmd/shop -repo prod            # orders in a directory made for the run
//	go run ./examples/shop/cmd/shop -repo prod -scene provided -data-dir /tmp/orders
//	go run ./examples/shop/cmd/shop -plan                 # show the plan and stop
//	go run ./examples/shop/cmd/shop -verify               # check every assembly and stop
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/7mind/gore"
	"github.com/7mind/gore/examples/shop"
)

func main() {
	repo := flag.String("repo", "dummy", "where orders are kept: prod or dummy")
	world := flag.String("world", "mock", "how payments are made: real or mock")
	scene := flag.String("scene", "managed", "who looks after the data directory: managed or provided")
	dataDir := flag.String("data-dir", "", "the data directory, with -scene provided")
	paymentsURL := flag.String("payments-url", "", "the payment service, with -world real")
	showPlan := flag.Bool("plan", false, "print the plan and stop")
	verify := flag.Bool("verify", false, "verify every assembly and stop")
	flag.Parse()

	if err := run(*repo, *world, *scene, *dataDir, *paymentsURL, *showPlan, *verify); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(repo, world, scene, dataDir, paymentsURL string, showPlan, verify bool) error {
	injector := distage.NewInjector(distage.CleanupTimeout(10 * time.Second))
	root := distage.KeyOf[*shop.Server]()
	if verify {
		report := injector.Verify(shop.App, distage.Roots(root), distage.Provided(shop.Settings...))
		fmt.Println(report)
		return report.Err()
	}

	// what the surroundings supply: here, the command line
	settings := distage.ModuleOf(
		distage.Make[io.Writer]().FromValue(os.Stderr),
		distage.Make[shop.FixedClock]().FromValue(shop.FixedClock(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))),
		distage.Make[string]().Named("data-dir").FromValue(dataDir),
		distage.Make[string]().Named("payments-url").FromValue(paymentsURL),
	)
	module := distage.ModuleOf(shop.App, settings)
	// a choice that is not one of its axis is reported when the activation is used
	activation := distage.Activate(
		shop.Repo.Is(shop.RepoKind(repo)),
		shop.World.Is(shop.WorldKind(world)),
		shop.Scene.Is(shop.SceneKind(scene)),
	)
	if showPlan {
		plan, err := injector.Plan(module, activation, root)
		if err != nil {
			return err
		}
		fmt.Println(plan)
		return nil
	}
	ctx := context.Background()
	return injector.Run(ctx, module, activation, func(server *shop.Server) error {
		for i, customer := range []string{"alice", "bob"} {
			order := shop.Order{ID: fmt.Sprintf("o-%d", i+1), Customer: customer, Amount: 100 * (i + 1)}
			receipt, err := server.Handle(ctx, shop.Request{ID: fmt.Sprintf("req-%d", i+1), Order: order})
			if err != nil {
				return err
			}
			fmt.Println(receipt)
		}
		for name, err := range server.Health(ctx) {
			fmt.Printf("health of %s: %v\n", name, err)
		}
		return nil
	})
}
