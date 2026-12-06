//go:build go1.27

package distage

// Combinators as generic methods, for toolchains that have them (Go 1.27 and later). They are thin
// forms of the package-level functions, which work on every supported toolchain.
//
// Zip and FlatAp have no method form: a method of Functoid[T] that mentions Functoid[Pair[T, B]] or
// Functoid[func(T) B] makes the compiler report an instantiation cycle.

// Map is the method form of the function [Map].
func (f Functoid[T]) Map[B any](g func(T) B) Functoid[B] { return Map(f, g) }

// Map2 is the method form of the function [Map2].
func (f Functoid[T]) Map2[B, C any](that Functoid[B], g func(T, B) C) Functoid[C] {
	return Map2(f, that, g)
}

// AnnotateType is the method form of the function [AnnotateType].
func (f Functoid[T]) AnnotateType[P any](name string) Functoid[T] { return AnnotateType[P](f, name) }
