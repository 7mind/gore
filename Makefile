# GO is the current Go release, GO126 the previous one; `nix develop` provides both.
GO ?= go
GO126 ?=
PKGS := ./...

.PHONY: test race vet test126 check gen mutants record

test:
	$(GO) test $(PKGS)

race:
	$(GO) test -race $(PKGS)

vet:
	$(GO) vet $(PKGS)

test126:
	@test -n "$(GO126)" || { echo "GO126 is not set; run inside 'nix develop'"; exit 2; }
	GOTOOLCHAIN=local $(GO126) test $(PKGS)

# the gate of every milestone
check: vet test race test126

gen:
	$(GO) generate $(PKGS)

# every mutant of the fixed list must be noticed by the tests
mutants:
	GO=$(GO) $(GO) run ./internal/tools/mutate

# re-record the conformance corpora from the Scala implementation (scala-cli, network)
record:
	$(GO) run ./internal/conformance/cmd/record
	$(GO) run ./internal/conformance/cmd/recordcli
