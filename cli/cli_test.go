package cli_test

import (
	"errors"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/7mind/gore/cli"
	"github.com/7mind/gore/internal/conformance/clicorpus"
)

func ep(raw []string, flags []string, values [][2]string, free []string) cli.EntrypointArgs {
	out := cli.EntrypointArgs{Raw: raw, FreeArgs: free}
	for _, f := range flags {
		out.Flags = append(out.Flags, cli.RawFlag{Name: f})
	}
	for _, v := range values {
		out.Values = append(out.Values, cli.RawValue{Name: v[0], Value: v[1]})
	}
	return out
}

func parse(t *testing.T, args ...string) cli.RoleAppArgs {
	t.Helper()
	got, err := cli.Parse(args)
	if err != nil {
		t.Fatalf("Parse(%q): %v", args, err)
	}
	return got
}

// Transcribed from upstream CliParserTest (izumi 27fc6cf7,
// fundamentals/fundamentals-platform/src/test/scala/izumi/fundamentals/platform/cli/CliParserTest.scala).
func TestUpstreamCliParserTest(t *testing.T) {
	global := ep([]string{"--help", "--x=y", "--logs=json"}, []string{"help"}, [][2]string{{"x", "y"}, {"logs", "json"}}, nil)
	for _, c := range []struct {
		args []string
		want cli.RoleAppArgs
	}{
		{
			[]string{"--help", "--x=y", "--logs=json", ":role1", "--config=xxx", "arg1", "arg2", ":role2"},
			cli.RoleAppArgs{GlobalParameters: global, Roles: []cli.RoleArgs{
				{Role: "role1", RoleParameters: ep([]string{"--config=xxx", "arg1", "arg2"}, nil, [][2]string{{"config", "xxx"}}, []string{"arg1", "arg2"})},
				{Role: "role2"},
			}},
		},
		{
			[]string{"--help", "--x=y", "--logs=json", ":role1", "--config=xxx", "arg1", "arg2", "--yyy=zzz", ":role2"},
			cli.RoleAppArgs{GlobalParameters: global, Roles: []cli.RoleArgs{
				{Role: "role1", RoleParameters: ep([]string{"--config=xxx", "arg1", "arg2", "--yyy=zzz"}, nil, [][2]string{{"config", "xxx"}, {"yyy", "zzz"}}, []string{"arg1", "arg2"})},
				{Role: "role2"},
			}},
		},
		{
			[]string{"--help", "--x=y", "--logsjson", ":role1", "--", "--config=xxx", "arg1", "arg2", "--yyy=zzz", ":role2"},
			cli.RoleAppArgs{
				GlobalParameters: ep([]string{"--help", "--x=y", "--logsjson"}, []string{"help", "logsjson"}, [][2]string{{"x", "y"}}, nil),
				Roles: []cli.RoleArgs{
					{Role: "role1", RoleParameters: ep([]string{"--", "--config=xxx", "arg1", "arg2", "--yyy=zzz"}, nil, nil, []string{"--config=xxx", "arg1", "arg2", "--yyy=zzz"})},
					{Role: "role2"},
				},
			},
		},
		{
			[]string{"-x", "-aa", "bb", "-x", ":role1", "-x", "-x", "y", "-x", "--xx=yy"},
			cli.RoleAppArgs{
				GlobalParameters: ep([]string{"-x", "-aa", "bb", "-x"}, []string{"x", "x"}, [][2]string{{"aa", "bb"}}, nil),
				Roles: []cli.RoleArgs{
					{Role: "role1", RoleParameters: ep([]string{"-x", "-x", "y", "-x", "--xx=yy"}, []string{"x", "x"}, [][2]string{{"x", "y"}, {"xx", "yy"}}, nil)},
				},
			},
		},
		{[]string{":init", "./tmp"}, cli.RoleAppArgs{Roles: []cli.RoleArgs{{Role: "init", RoleParameters: ep([]string{"./tmp"}, nil, nil, []string{"./tmp"})}}}},
		{[]string{":init", "--target=./tmp"}, cli.RoleAppArgs{Roles: []cli.RoleArgs{{Role: "init", RoleParameters: ep([]string{"--target=./tmp"}, nil, [][2]string{{"target", "./tmp"}}, nil)}}}},
		{[]string{":init", "-t", "./tmp"}, cli.RoleAppArgs{Roles: []cli.RoleArgs{{Role: "init", RoleParameters: ep([]string{"-t", "./tmp"}, nil, [][2]string{{"t", "./tmp"}}, nil)}}}},
	} {
		got := parse(t, c.args...)
		// the canonical form does not tell nil from empty, which the test does not care about
		if a, b := clicorpus.Canon(got, nil), clicorpus.Canon(c.want, nil); a != b {
			t.Errorf("Parse(%q)\n got %s\nwant %s", c.args, a, b)
		}
	}
	if got := parse(t, "-x"); !reflect.DeepEqual(got.GlobalParameters.Flags, []cli.RawFlag{{Name: "x"}}) {
		t.Errorf("-x: %+v", got)
	}
	if got := parse(t, "-x", "value"); !reflect.DeepEqual(got.GlobalParameters.Values, []cli.RawValue{{Name: "x", Value: "value"}}) {
		t.Errorf("-x value: %+v", got)
	}
	if got := parse(t, "--x=value"); !reflect.DeepEqual(got.GlobalParameters.Values, []cli.RawValue{{Name: "x", Value: "value"}}) {
		t.Errorf("--x=value: %+v", got)
	}
}

// The rules that the package documentation states.
func TestParseRules(t *testing.T) {
	// a role starts wherever its name stands, also after "--"
	got := parse(t, ":a", "--", "x", ":b", "y")
	if len(got.Roles) != 2 || got.Roles[1].Role != "b" || !reflect.DeepEqual(got.Roles[0].RoleParameters.FreeArgs, []string{"x"}) {
		t.Errorf("a role after --: %+v", got)
	}
	// a lone colon is an argument, and a role name may contain colons
	got = parse(t, ":", ":a:b", ":")
	if !reflect.DeepEqual(got.GlobalParameters.FreeArgs, []string{":"}) || got.Roles[0].Role != "a:b" || !reflect.DeepEqual(got.Roles[0].RoleParameters.FreeArgs, []string{":"}) {
		t.Errorf("colons: %+v", got)
	}
	// "--name value" is a value too; a single dash never splits at "="
	got = parse(t, "--name", "value", "-a=b", "free")
	if !reflect.DeepEqual(got.GlobalParameters.Values, []cli.RawValue{{Name: "name", Value: "value"}, {Name: "a=b", Value: "free"}}) || got.GlobalParameters.FreeArgs != nil {
		t.Errorf("values: %+v", got)
	}
	// free arguments and options interleave; a flag at the end stays a flag
	got = parse(t, "one", "-f", "--g", "--h=1", "two", "-k")
	g := got.GlobalParameters
	if !reflect.DeepEqual(g.FreeArgs, []string{"one", "two"}) || !reflect.DeepEqual(g.Flags, []cli.RawFlag{{Name: "f"}, {Name: "g"}, {Name: "k"}}) || !reflect.DeepEqual(g.Values, []cli.RawValue{{Name: "h", Value: "1"}}) {
		t.Errorf("interleaved: %+v", g)
	}
	// only the first "=" splits; names and values may be empty
	got = parse(t, "--a=b=c", "--=v", "--x=", "-")
	g = got.GlobalParameters
	if !reflect.DeepEqual(g.Values, []cli.RawValue{{Name: "a", Value: "b=c"}, {Name: "", Value: "v"}, {Name: "x", Value: ""}}) || !reflect.DeepEqual(g.Flags, []cli.RawFlag{{Name: ""}}) {
		t.Errorf("edges: %+v", g)
	}
	// nothing at all
	if got = parse(t); got.Roles != nil || len(got.GlobalParameters.Raw) != 0 {
		t.Errorf("empty: %+v", got)
	}
	// the arguments are kept as they were given
	in := []string{"-a", ":r", "--", "-b"}
	got = parse(t, in...)
	if !reflect.DeepEqual(got.GlobalParameters.Raw, []string{"-a"}) || !reflect.DeepEqual(got.Roles[0].RoleParameters.Raw, []string{"--", "-b"}) {
		t.Errorf("raw: %+v", got)
	}
}

func TestDuplicatedRoles(t *testing.T) {
	got, err := cli.Parse([]string{":b", "-x", ":a", ":b", ":c", ":a", ":a"})
	var dup *cli.DuplicatedRolesError
	if !errors.As(err, &dup) || !reflect.DeepEqual(dup.Roles, []string{"a", "b"}) || err.Error() != "duplicated roles: a, b" {
		t.Fatalf("err = %v", err)
	}
	if len(got.Roles) != 6 {
		t.Fatalf("the arguments are returned with the error: %+v", got)
	}
}

// Every recorded answer of the upstream parser, and the help it renders.
func TestCorpus(t *testing.T) {
	c, err := clicorpus.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range c.Header {
		t.Log(h)
	}
	var withRoles, errs, mismatches int
	for _, cs := range c.Cases {
		parsed, perr := cli.Parse(cs.Args)
		got := clicorpus.Canon(parsed, perr)
		if perr != nil {
			errs++
		}
		if len(parsed.Roles) > 0 {
			withRoles++
		}
		if got != cs.Upstream {
			mismatches++
			if mismatches <= 5 {
				t.Errorf("Parse(%q)\n upstream: %s\n here:     %s", cs.Args, cs.Upstream, got)
			}
		}
	}
	t.Logf("%d command lines (%d with roles, %d with duplicated roles): %d mismatches", len(c.Cases), withRoles, errs, mismatches)
	if len(c.Cases) < 30000 || errs == 0 || withRoles == 0 {
		t.Fatalf("the corpus lost its subject: %d cases, %d with roles, %d errors", len(c.Cases), withRoles, errs)
	}
	if mismatches > 0 {
		t.Fatalf("%d mismatches with upstream", mismatches)
	}
}

// The schemas that internal/conformance/clicorpus/cli.scala builds for the upstream formatter.
func docSchemas() map[string]cli.ParserSchema {
	launcher := cli.NewParserDef()
	launcher.Arg("log-level-root", "ll", "root log level", "{trace|debug|info|warn|error|critical}")
	launcher.Arg("log-format", "lf", "log format", "{text|json}")
	launcher.Flag("debug-dump-graph", "", "dump DI graph for debugging")
	launcher.Arg("use", "u", "activate a choice on functionality axis", "<axis>:<choice>")

	convert := cli.NewParserDef()
	convert.Arg("quality", "q", "output quality", "<0..100>")
	convert.Flag("force", "f", "overwrite the output")
	convert.Arg("format", "", "output format", "{jpg|png}")
	convert.Flag("quiet", "", "print nothing")

	multiline := cli.NewParserDef()
	multiline.Arg("alpha", "a", "first line\nsecond line", "<v>")
	multiline.Flag("beta", "", "")

	baseDoc := "izumi/distage role application launcher\n\nGeneral commandline format:\n\n  * launcher [launcher options] [:role-name [role options] -- <role-args>]"
	notes := "Notes:\n\n  * Example:\n\n    launcher :help :my-role -- my-role-arg :role2\n\nAvailable functionality choices:\n  - repo:\n    - prod\n    - dummy"

	return map[string]cli.ParserSchema{
		"launcher": {
			GlobalArgsSchema: cli.GlobalArgsSchema{Parser: launcher, Doc: baseDoc, Notes: notes},
			Descriptors: []cli.RoleParserSchema{
				{ID: "convert", Parser: convert, Doc: "convert images", Notes: "Notes:\n\n  * the input is not modified", FreeArgsAllowed: true},
				{ID: "help", Doc: "show commandline help"},
				{ID: "bare", Parser: cli.NewParserDef()},
				{ID: "args-only", FreeArgsAllowed: true},
			},
		},
		"empty":      {},
		"global-doc": {GlobalArgsSchema: cli.GlobalArgsSchema{Doc: "just a doc"}},
		"roles-only": {Descriptors: []cli.RoleParserSchema{
			{ID: "a", Parser: convert},
			{ID: "b", Doc: "b doc", Notes: "b notes", FreeArgsAllowed: true},
		}},
		"whitespace": {
			GlobalArgsSchema: cli.GlobalArgsSchema{Parser: multiline, Doc: "\n\n  doc with\n\n  blank lines \n\n", Notes: "\tnotes\twith tabs\t\n"},
			Descriptors:      []cli.RoleParserSchema{{ID: "w", Parser: multiline, Doc: "  d  ", Notes: "n\n\nn2", FreeArgsAllowed: true}},
		},
		"options-no-doc": {
			GlobalArgsSchema: cli.GlobalArgsSchema{Parser: convert, Notes: "notes only"},
			Descriptors:      []cli.RoleParserSchema{{ID: "z", Notes: "only notes"}},
		},
	}
}

func TestHelpIsUpstreamsByteForByte(t *testing.T) {
	c, err := clicorpus.Load()
	if err != nil {
		t.Fatal(err)
	}
	schemas := docSchemas()
	if len(c.Docs) != len(schemas) || len(schemas) != len(clicorpus.DocNames) {
		t.Fatalf("%d recorded schemas, %d here", len(c.Docs), len(schemas))
	}
	for _, name := range clicorpus.DocNames {
		want, ok := c.Docs[name]
		if !ok {
			t.Fatalf("no recorded help for %s", name)
		}
		if got := cli.MakeDocs(schemas[name], false); got != want {
			t.Errorf("schema %s\n--- upstream\n%q\n--- here\n%q", name, want, got)
		}
	}
	if !strings.Contains(c.Docs["launcher"], "  Options:\n  \n    -ll {trace|debug|info|warn|error|critical}, --log-level-root={trace|debug|info|warn|error|critical}\n        root log level\n") {
		t.Errorf("the recorded help is not what the test thinks it is:\n%s", c.Docs["launcher"])
	}
}

// With colors the text is the same, with names wrapped in escape sequences.
func TestHelpColors(t *testing.T) {
	ansi := regexp.MustCompile("\x1b\\[[0-9]+m")
	for name, schema := range docSchemas() {
		plain, colored := cli.MakeDocs(schema, false), cli.MakeDocs(schema, true)
		if got := ansi.ReplaceAllString(colored, ""); got != plain {
			t.Errorf("schema %s: colors change the text:\n%q\n%q", name, got, plain)
		}
		if strings.Contains(plain, "\x1b") {
			t.Errorf("schema %s: escape sequences without colors", name)
		}
	}
	def := cli.NewParserDef()
	def.Arg("port", "p", "the port", "<n>")
	def.Flag("quiet", "", "say nothing")
	got := cli.MakeDocs(cli.ParserSchema{Descriptors: []cli.RoleParserSchema{{ID: "serve", Parser: def, FreeArgsAllowed: true}}}, true)
	want := "\x1b[32m\x1b[1m:serve\x1b[0m\x1b[33m [options]\x1b[0m\x1b[35m <args>\x1b[0m\n\n" +
		"  Options:\n  \n    \x1b[33m-p\x1b[0m <n>, \x1b[33m--port\x1b[0m=<n>\n        the port\n    \n    \x1b[33m-quiet\x1b[0m\n        say nothing\n"
	if got != want {
		t.Errorf("colored help:\n%q\nwant\n%q", got, want)
	}
}

func TestParserDef(t *testing.T) {
	def := cli.NewParserDef()
	listen := def.Arg("listen", "l", "address", "<addr>")
	verbose := def.Flag("verbose", "v", "more output")
	plain := def.Flag("plain", "", "no short name")
	if err := def.Err(); err != nil {
		t.Fatal(err)
	}
	if def.IsEmpty() || !reflect.DeepEqual(def.Enumerate(), []cli.ArgDef{listen, verbose, plain}) {
		t.Fatalf("enumerate: %+v", def.Enumerate())
	}
	def.Enumerate()[0].Long = "changed"
	if def.Enumerate()[0].Long != "listen" {
		t.Fatal("Enumerate exposes the definition")
	}
	for _, c := range []struct {
		def  cli.ArgDef
		name string
		want bool
	}{{listen, "listen", true}, {listen, "l", true}, {listen, "li", false}, {plain, "plain", true}, {plain, "", false}} {
		if got := c.def.Matches(c.name); got != c.want {
			t.Errorf("%v matches %q: %v", c.def, c.name, got)
		}
	}
	if listen.String() != "-l, --listen" || verbose.String() != "-v, -verbose" || plain.String() != "-plain" {
		t.Errorf("names: %s | %s | %s", listen, verbose, plain)
	}

	args := parse(t, "-l", "a", "--verbose", "--listen=b", "-x", "c", "-v").GlobalParameters
	if v, ok := args.FindValue(listen); !ok || v.Value != "a" {
		t.Errorf("FindValue = %v, %v", v, ok)
	}
	if vs := args.FindValues(listen); !reflect.DeepEqual(vs, []cli.RawValue{{Name: "l", Value: "a"}, {Name: "listen", Value: "b"}}) {
		t.Errorf("FindValues = %v", vs)
	}
	if _, ok := args.FindValue(verbose); ok || !args.HasFlag(verbose) || args.HasFlag(plain) || args.HasFlag(listen) {
		t.Errorf("flags: %+v", args)
	}
	if vs := args.FindValues(plain); vs != nil {
		t.Errorf("FindValues of an absent option = %v", vs)
	}

	// a nil definition declares nothing and can be asked everything
	var none *cli.ParserDef
	if !none.IsEmpty() || none.Enumerate() != nil || none.Err() != nil || none.Check(cli.EntrypointArgs{}, false) != nil {
		t.Error("a nil definition is not empty")
	}
	if a := none.Flag("x", "", "doc"); a.Long != "x" || !none.IsEmpty() {
		t.Errorf("declaring on nil: %+v", a)
	}
}

func TestParserDefMistakes(t *testing.T) {
	for want, declare := range map[string]func(*cli.ParserDef){
		`an option needs a name`: func(d *cli.ParserDef) { d.Flag("", "x", "") },
		`the long name "--port" of an option must be given without dashes`:  func(d *cli.ParserDef) { d.Arg("--port", "", "", "") },
		`the short name "-p" of an option must be given without dashes`:     func(d *cli.ParserDef) { d.Arg("port", "-p", "", "") },
		`the long name "a=b" of an option must not contain '=' or a space`:  func(d *cli.ParserDef) { d.Flag("a=b", "", "") },
		`the short name "a b" of an option must not contain '=' or a space`: func(d *cli.ParserDef) { d.Flag("ab", "a b", "") },
		`the option "x" has the same short and long name`:                   func(d *cli.ParserDef) { d.Flag("x", "x", "") },
		`the option name "port" is declared twice`:                          func(d *cli.ParserDef) { d.Arg("port", "", "", ""); d.Flag("port", "", "") },
		`the option name "p" is declared twice`:                             func(d *cli.ParserDef) { d.Arg("port", "p", "", ""); d.Flag("path", "p", "") },
		`the option name "u" is declared twice`:                             func(d *cli.ParserDef) { d.Arg("use", "u", "", ""); d.Flag("u", "", "") },
	} {
		def := cli.NewParserDef()
		declare(def)
		if err := def.Err(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
	// a correct definition after a faulty one does not hide the fault, and the fault does not spread
	def := cli.NewParserDef()
	def.Flag("", "", "")
	def.Flag("fine", "f", "")
	if err := def.Err(); err == nil || strings.Count(err.Error(), "\n") != 0 {
		t.Errorf("err = %v", err)
	}
}

func TestCheck(t *testing.T) {
	def := cli.NewParserDef()
	def.Arg("listen", "l", "address", "<addr>")
	def.Flag("verbose", "v", "more output")

	ok := parse(t, "-l", "a", "--listen=b", "-v", "--verbose").GlobalParameters
	if err := def.Check(ok, false); err != nil {
		t.Fatalf("valid arguments: %v", err)
	}
	if err := def.Check(parse(t, "-v", "--", "x", "y").GlobalParameters, true); err != nil {
		t.Fatalf("free arguments where they are accepted: %v", err)
	}
	for _, c := range []struct {
		args []string
		free bool
		want []string
	}{
		{[]string{"-x"}, false, []string{`unknown option "x"`}},
		{[]string{"--y=1"}, false, []string{`unknown option "y"`}},
		{[]string{"-l"}, false, []string{`the option -l, --listen needs a value`}},
		{[]string{"--listen"}, false, []string{`the option -l, --listen needs a value`}},
		{[]string{"-v", "file"}, true, []string{`the flag -v, -verbose takes no value, but was given "file"; write free arguments after "--"`}},
		{[]string{"--verbose=1"}, false, []string{`the flag -v, -verbose takes no value, but was given "1"; write free arguments after "--"`}},
		{[]string{"a", "b"}, false, []string{`unexpected arguments: a b`}},
		{[]string{"x", "-q", "--z=1", "-l"}, false, []string{`unknown option "q"`, `the option -l, --listen needs a value`, `unknown option "z"`, `unexpected arguments: x`}},
	} {
		err := def.Check(parse(t, c.args...).GlobalParameters, c.free)
		var usage *cli.UsageError
		if !errors.As(err, &usage) || !reflect.DeepEqual(usage.Problems, c.want) || err.Error() != strings.Join(c.want, "\n") {
			t.Errorf("Check(%q) = %v\nwant %q", c.args, err, c.want)
		}
	}
}
