//go:build go1.27

package distage

import (
	"reflect"
	"strings"
	"testing"
)

// The method forms available from Go 1.27 are the package-level combinators.
func TestCombinatorMethods(t *testing.T) {
	type Replication struct{ primary, replica *pgRepo }
	f := Fn2(func(primary, replica *pgRepo) *Replication { return &Replication{primary, replica} }).
		AnnotateArg(0, "primary").
		AnnotateType[*pgRepo]("replica").
		Map(func(r *Replication) string { return r.primary.dsn + ">" + r.replica.dsn }).
		Map2(Fn1(func(l *Logger) string { return l.prefix }), func(s, prefix string) string { return prefix + s })
	p := mustProvider(t, f)
	want := keys(NamedKey[*pgRepo]("primary"), NamedKey[*pgRepo]("replica"), KeyOf[*Logger]())
	if !reflect.DeepEqual(p.Dependencies(), want) {
		t.Fatalf("dependencies = %v", p.Dependencies())
	}
	v := call(t, p, map[Key]any{want[0]: &pgRepo{dsn: "a"}, want[1]: &pgRepo{dsn: "b"}, want[2]: &Logger{prefix: "p:"}})
	if v != "p:a>b" {
		t.Fatalf("v = %v", v)
	}
	if _, err := Pure(1).AnnotateType[string]("x").Provider(); err == nil || !strings.Contains(err.Error(), "0 unnamed parameters") {
		t.Fatalf("err = %v", err)
	}
}
