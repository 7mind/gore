package roles_test

import (
	"strings"
	"testing"

	distage "github.com/7mind/gore"
	"github.com/7mind/gore/cli"
	"github.com/7mind/gore/roles"
)

// checkedApp has a defect that shows only with the production repository: nothing binds the DSN.
func checkedApp(j *journal) roles.App {
	return roles.App{Name: "checked", Module: distage.ModuleOf(
		roles.Bundled,
		distage.Make[string]().Named("repo").Tagged(repoAxis.Is("prod")).From(distage.Fn1(func(dsn string) string {
			j.add("constructed the repository")
			return "postgres at " + dsn
		}).AnnotateArg(0, "dsn")),
		distage.Make[string]().Named("repo").Tagged(repoAxis.Is("dummy")).FromValue("memory"),
		distage.Make[string]().Named("world").Tagged(worldAxis.Is("real")).FromValue("internet"),
		distage.Make[string]().Named("world").Tagged(worldAxis.Is("mock")).FromValue("fake"),
		serviceRole(j, "api", str("repo")),
		taskRole(j, "report", str("world")),
		taskRole(j, "plain"),
	)}
}

// The counterpart of upstream PlanCheck: every role under every activation, without running
// anything.
func TestCheck(t *testing.T) {
	j := &journal{}
	app := checkedApp(j)

	report := app.Check(roles.CheckConfig{})
	if report.OK() || report.Invalid != nil || len(report.Failures) != 1 {
		t.Fatalf("report:\n%s", report)
	}
	f := report.Failures[0]
	if f.Kind != distage.MissingBinding || f.Key != str("dsn") || f.Under.String() != "repo:prod" || !strings.Contains(f.Counterexample.String(), "repo:prod") {
		t.Fatalf("failure: %+v", f)
	}
	// the path starts at a role: at the service, or at the set of all services that :all-roles needs
	if len(f.Path) < 3 || f.Path[len(f.Path)-2] != str("repo") || f.Path[len(f.Path)-1] != str("dsn") {
		t.Fatalf("path: %v", f.Path)
	}
	if err := report.Err(); err == nil || !strings.Contains(err.Error(), "missing binding: string@dsn") {
		t.Fatalf("err = %v", err)
	}

	for name, cfg := range map[string]roles.CheckConfig{
		"the defective choice excluded":    {ExcludeActivations: "repo:prod"},
		"with empty parts and spaces":      {ExcludeActivations: " | repo:prod |  | world:mock repo:dummy | "},
		"only roles without the defect":    {Roles: "report plain help"},
		"role names with their colons":     {Roles: ":report :plain"},
		"all roles but the defective ones": {Roles: "* -api -all-roles"},
		"the DSN comes from outside":       {Options: []distage.VerifyOption{distage.Provided(str("dsn"))}},
		"an asterisk and an exclusion":     {Roles: "*", ExcludeActivations: "repo:prod world:real | repo:prod world:mock"},
		"several spaces between the names": {Roles: "  report    plain  "},
	} {
		if r := app.Check(cfg); !r.OK() {
			t.Errorf("%s:\n%s", name, r)
		}
	}

	// an exclusion of several choices forbids their combination only
	narrow := app.Check(roles.CheckConfig{ExcludeActivations: "repo:prod world:mock"})
	if narrow.OK() || len(narrow.Failures) != 1 || narrow.Failures[0].Counterexample.String() != "repo:prod, world:real" {
		t.Fatalf("report:\n%s", narrow)
	}
	// a set of all services is a way to the defect too
	if r := app.Check(roles.CheckConfig{Roles: "all-roles"}); r.OK() || len(r.Failures) != 1 || r.Failures[0].Key != str("dsn") {
		t.Fatalf("report:\n%s", r)
	}
	// nothing was constructed and no role ran
	wantEvents(t, j)
}

func TestCheckRefusesWhatItCannotUnderstand(t *testing.T) {
	j := &journal{}
	app := checkedApp(j)
	for want, cfg := range map[string]roles.CheckConfig{
		`unknown roles in the selection "nope report nix": nope, nix`:                               {Roles: "nope report nix"},
		`unknown roles in the selection "* -nope": nope`:                                            {Roles: "* -nope"},
		`invalid role selection "* report"; the syntax is "*" for all roles`:                        {Roles: "* report"},
		`invalid role selection "report -api"`:                                                      {Roles: "report -api"},
		`invalid role selection "-api"`:                                                             {Roles: "-api"},
		`invalid role selection "* -"`:                                                              {Roles: "* -"},
		`invalid role selection "report *"`:                                                         {Roles: "report *"},
		`the selection "* -api -report -plain -help -all-tasks -all-roles" leaves no role to check`: {Roles: "* -api -report -plain -help -all-tasks -all-roles"},
		`the excluded activation "mode:test": unknown axis "mode"`:                                  {ExcludeActivations: "repo:prod | mode:test"},
		`the excluded activation "repo": invalid axis choice "repo"`:                                {ExcludeActivations: "repo"},
		`the excluded activation "repo:staging": unknown choice "staging"`:                          {ExcludeActivations: "repo:staging"},
		`the excluded activation "repo:prod repo:dummy": conflicting choices`:                       {ExcludeActivations: "repo:prod repo:dummy"},
	} {
		r := app.Check(cfg)
		if r.OK() || r.Invalid == nil || !strings.Contains(r.Invalid.Error(), want) || r.Err() == nil {
			t.Errorf("want %q, got:\n%s", want, r)
		}
	}
	if r := app.Check(roles.CheckConfig{Roles: "nope"}); !strings.Contains(r.Invalid.Error(), "Available roles:\n[ ] all-roles, service *roles.runAllRoles, defined at roles/bundled.go:") {
		t.Errorf("the available roles are not listed:\n%v", r.Invalid)
	}

	// mistakes in the declaration of roles and options
	clash := roles.App{Module: distage.ModuleOf(taskRole(j, "a"), roles.MakeTask[*task](descriptor("a")).Named("other").FromValue(&task{j: j}))}
	if r := clash.Check(roles.CheckConfig{}); r.Invalid == nil || !strings.Contains(r.Invalid.Error(), `role name clash: "a"`) {
		t.Errorf("report:\n%s", r)
	}
	bad := cli.NewParserDef()
	bad.Arg("use", "", "", "")
	withOptions := roles.App{Options: bad, Module: distage.ModuleOf(taskRole(j, "a"))}
	if r := withOptions.Check(roles.CheckConfig{}); r.Invalid == nil || !strings.Contains(r.Invalid.Error(), `the options of the application are declared wrongly: the option name "use" is declared twice`) {
		t.Errorf("report:\n%s", r)
	}
	none := roles.App{Module: distage.ModuleOf(distage.Make[int]().FromValue(1))}
	if r := none.Check(roles.CheckConfig{}); r.Invalid == nil || !strings.Contains(r.Invalid.Error(), "leaves no role to check\n\nthe application declares no roles") {
		t.Errorf("report:\n%s", r)
	}
	wantEvents(t, j)
}

// A binding of a role that no activation ever selects fails the check, as it fails verification.
func TestCheckFindsBindingsThatAreNeverUsed(t *testing.T) {
	j := &journal{}
	d := descriptor("r")
	app := roles.App{Module: distage.ModuleOf(
		roles.MakeTask[*task](d).FromValue(&task{id: "default", j: j}),
		roles.MakeTask[*task](d).Tagged(repoAxis.Is("prod")).FromValue(&task{id: "prod", j: j}),
		roles.MakeTask[*task](d).Tagged(repoAxis.Is("dummy")).FromValue(&task{id: "dummy", j: j}),
	)}
	r := app.Check(roles.CheckConfig{})
	if r.OK() || len(r.Failures) != 0 || len(r.Unused) != 1 || len(r.Unused[0].Tags) != 0 {
		t.Fatalf("report:\n%s", r)
	}
	if r := app.Check(roles.CheckConfig{Options: []distage.VerifyOption{distage.AllowUnused()}}); !r.OK() || len(r.Unused) != 1 {
		t.Fatalf("report:\n%s", r)
	}
	// what the launcher provides and no role uses is not such a binding
	plain := roles.App{Module: distage.ModuleOf(roles.Bundled, taskRole(j, "t"), serviceRole(j, "s"))}
	if r := plain.Check(roles.CheckConfig{}); !r.OK() || len(r.Unused) != 0 || r.Examined == 0 {
		t.Fatalf("report:\n%s", r)
	}
}

// The check that README.md shows for the example application of example_test.go.
func TestTheExampleIsWired(t *testing.T) {
	if err := Shop.Check(roles.CheckConfig{}).Err(); err != nil {
		t.Fatal(err)
	}
}
