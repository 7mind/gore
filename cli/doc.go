// Package cli parses the command line of an application that has several entrypoints, called
// roles. It is a port of the parser of the distage role launcher and gives the same results.
//
// # Syntax
//
//	[OPTION...] [ROLE...]
//
//	OPTION is one of
//	  --flag-name
//	  --value-name=value
//	  -flag
//	  -name value
//
//	ROLE is :role-name [OPTION...] [--] [<role-argument>...]
//
// For example:
//
//	app -u repo:dummy --log-format=json :api --listen=:8080 :convert -- input.txt output.jpg
//
// What precedes the first role belongs to the application; every role has options and free
// arguments of its own. A role may be named once.
//
// # Rules
//
// The rules are few, and they are applied without knowing which options exist:
//
//   - An argument that starts with a colon and is longer than the colon starts a role, wherever
//     it stands, also after "--".
//   - "--name=value" is a value. "--name" and "-name" are flags.
//   - A flag followed by an argument that does not start with a dash becomes a value: "-name
//     value". This holds for "--name value" too, and it means that a flag cannot be followed
//     directly by a free argument.
//   - "--" ends the options of a role: what follows, up to the next role, are free arguments.
//   - Anything else is a free argument.
//
// [Parse] applies these rules and nothing more. Which options an application or a role accepts is
// declared with a [ParserDef]; [ParserDef.Check] compares parsed arguments with it, and [MakeDocs]
// renders the help.
package cli
