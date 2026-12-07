package distage

import (
	"fmt"
	"math/rand"
	"testing"
)

// layeredModule builds a module of named int components in which every key has a binding under
// every activation. Three keys in ten fork on one axis, with a binding per choice; every binding
// depends on two later keys. It returns the module, its axes and a complete activation.
func layeredModule(keys, axes, choices int) (Module, Activation) {
	r := rand.New(rand.NewSource(1))
	axis := make([]Axis[string], axes)
	var activation []Choice
	for a := range axis {
		cs := make([]string, choices)
		for c := range cs {
			cs[c] = fmt.Sprintf("c%d", c)
		}
		axis[a] = DefineAxis(fmt.Sprintf("axis%d", a), cs...)
		activation = append(activation, axis[a].Is(cs[r.Intn(choices)]))
	}
	name := func(k int) string { return fmt.Sprintf("k%d", k) }
	provider := func(k int) Functoid[int] {
		f := Fn0(func() int { return k })
		for j := 0; j < 2 && k+1 < keys; j++ {
			f = f.AddDependency(NamedKey[int](name(k + 1 + r.Intn(min(keys-k-1, 40)))))
		}
		return f
	}
	defs := make([]Def, 0, keys*2)
	for k := 0; k < keys; k++ {
		if r.Float64() < 0.3 {
			a := axis[r.Intn(axes)]
			for _, c := range a.Choices() {
				defs = append(defs, Make[int]().Named(name(k)).Tagged(a.Is(c)).From(provider(k)))
			}
		} else {
			defs = append(defs, Make[int]().Named(name(k)).From(provider(k)))
		}
	}
	return ModuleOf(defs...), Activate(activation...)
}

var benchSizes = []struct{ keys, axes, choices int }{{100, 4, 2}, {1000, 8, 3}, {10000, 12, 3}}

func BenchmarkPlan(b *testing.B) {
	for _, s := range benchSizes {
		module, activation := layeredModule(s.keys, s.axes, s.choices)
		inj := NewInjector()
		b.Run(fmt.Sprintf("keys=%d", s.keys), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				plan, err := inj.Plan(module, activation, NamedKey[int]("k0"))
				if err != nil {
					b.Fatal(err)
				}
				sink = plan
			}
		})
	}
}

func BenchmarkVerify(b *testing.B) {
	for _, s := range benchSizes {
		module, _ := layeredModule(s.keys, s.axes, s.choices)
		inj := NewInjector()
		b.Run(fmt.Sprintf("keys=%d/axes=%dx%d", s.keys, s.axes, s.choices), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				// A key that is needed only under one choice of an axis and has a binding per
				// choice of that axis leaves bindings unused. That is expected of this module.
				report := inj.Verify(module, Roots(NamedKey[int]("k0")), AllowUnused())
				if !report.OK() {
					b.Fatal(report)
				}
				sink = report
			}
		})
	}
}

func BenchmarkProduce(b *testing.B) {
	for _, s := range benchSizes {
		module, activation := layeredModule(s.keys, s.axes, s.choices)
		inj := NewInjector()
		plan, err := inj.Plan(module, activation, NamedKey[int]("k0"))
		if err != nil {
			b.Fatal(err)
		}
		b.Run(fmt.Sprintf("keys=%d/steps=%d", s.keys, len(plan.steps)), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				loc, err := inj.Produce(bg, plan)
				if err != nil {
					b.Fatal(err)
				}
				if err := loc.Close(bg); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
