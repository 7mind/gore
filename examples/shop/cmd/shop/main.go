// Command shop is the example application as a program with several entrypoints.
//
//	go run ./examples/shop/cmd/shop :help
//	go run ./examples/shop/cmd/shop :seed alice:100 bob:200
//	go run ./examples/shop/cmd/shop :api --listen=127.0.0.1:8080
//	go run ./examples/shop/cmd/shop -u repo:prod :seed alice:100 :api
//
// Which roles there are, and how the application is put together under each choice, is in
// package shop.
package main

import (
	"github.com/7mind/gore/examples/shop"
	"github.com/7mind/gore/roles"
)

func main() { roles.Main(shop.Launcher) }
