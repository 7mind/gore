# GO is the current Go release, GO126 the previous one; `nix develop` provides both.
GO ?= go
GO126 ?=
PKGS := ./...

.PHONY: test race vet test126 check gen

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
