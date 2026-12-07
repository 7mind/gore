package distage

import (
	"reflect"
	"regexp"
)

// Key identifies a component: its type and, optionally, a name that tells apart several components
// of one type.
//
// Type identity is that of [reflect.Type]: an interface and its implementation, a pointer and its
// element, two defined types with one underlying type, and two instantiations of a generic type are
// all different keys.
type Key struct {
	Type reflect.Type
	Name string
}

// KeyOf returns the unnamed key of type T.
func KeyOf[T any]() Key { return Key{Type: reflect.TypeFor[T]()} }

// NamedKey returns the key of type T with a name.
func NamedKey[T any](name string) Key { return Key{Type: reflect.TypeFor[T](), Name: name} }

// Named returns the key of the same type with the given name.
func (k Key) Named(name string) Key { return Key{Type: k.Type, Name: name} }

// importPath matches the directories of an import path in the name of a type.
var importPath = regexp.MustCompile(`(?:[A-Za-z0-9_.~-]+/)+`)

// typeName names a type the way reflect does, with one difference: the type arguments of a
// generic type are qualified by their package name too, not by the whole import path.
func typeName(t reflect.Type) string {
	return importPath.ReplaceAllString(t.String(), "")
}

// String renders the key as "type" or "type@name".
func (k Key) String() string {
	t := "<nil>"
	if k.Type != nil {
		t = typeName(k.Type)
	}
	if k.Name == "" {
		return t
	}
	return t + "@" + k.Name
}
