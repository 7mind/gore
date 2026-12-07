package cli

import "strings"

// ANSI escape sequences, as scala.Console has them.
const (
	ansiReset   = "\x1b[0m"
	ansiBold    = "\x1b[1m"
	ansiGreen   = "\x1b[32m"
	ansiYellow  = "\x1b[33m"
	ansiMagenta = "\x1b[35m"
)

// MakeDocs renders the help of an application: the options of the application, then one section
// per role in the given order. With colors, names are highlighted with ANSI escape sequences.
//
// The text is that of the distage role launcher, byte for byte, which includes lines that
// consist of indentation only.
func MakeDocs(schema ParserSchema, colors bool) string {
	var sb strings.Builder
	g := schema.GlobalArgsSchema
	if main := formatParser(g.Parser, g.Doc, g.Notes, 2, 0, colors); main != "" {
		sb.WriteString(main)
		sb.WriteString("\n\n")
	}
	roles := make([]string, len(schema.Descriptors))
	for i, d := range schema.Descriptors {
		roles[i] = formatRoleHelp(d, colors)
	}
	sb.WriteString(strings.Join(roles, "\n"))
	return sb.String()
}

func paint(s string, colors bool, codes ...string) string {
	if !colors {
		return s
	}
	return strings.Join(codes, "") + s + ansiReset
}

func formatRoleHelp(rb RoleParserSchema, colors bool) string {
	var sb strings.Builder
	sb.WriteString(paint(":"+rb.ID, colors, ansiGreen, ansiBold))
	if !rb.Parser.IsEmpty() {
		sb.WriteString(paint(" [options]", colors, ansiYellow))
	}
	if rb.FreeArgsAllowed {
		sb.WriteString(paint(" <args>", colors, ansiMagenta))
	}
	sb.WriteString("\n")
	if doc := formatParser(rb.Parser, rb.Doc, rb.Notes, 2, 2, colors); doc != "" {
		sb.WriteString("\n")
		sb.WriteString(doc)
		sb.WriteString("\n")
	}
	return sb.String()
}

// shift indents every line, empty ones too.
func shift(s string, delta int) string {
	pad := strings.Repeat(" ", delta)
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = pad + line
	}
	return strings.Join(lines, "\n")
}

// trim removes what java.lang.String.trim removes: characters up to U+0020 at both ends.
func trim(s string) string {
	return strings.TrimFunc(s, func(r rune) bool { return r <= ' ' })
}

func formatParser(parser *ParserDef, doc, notes string, optShift, docShift int, colors bool) string {
	var parts []string
	if doc != "" {
		parts = append(parts, shift(trim(doc), docShift))
	}
	if !parser.IsEmpty() {
		opts := make([]string, 0, len(parser.args))
		for _, a := range parser.args {
			opts = append(opts, formatArg(a, colors))
		}
		text := "Options:\n\n" + shift(strings.Join(opts, "\n\n"), 2) + "\n"
		parts = append(parts, shift(trim(text), optShift))
	}
	if notes != "" {
		parts = append(parts, shift(trim(notes), docShift))
	}
	return strings.Join(parts, "\n\n")
}

func formatArg(a ArgDef, colors bool) string {
	usage := formatInfo(false, a, colors)
	if a.Short != "" {
		usage = formatInfo(true, a, colors) + ", " + usage
	}
	return usage + "\n    " + a.Doc
}

func formatInfo(short bool, a ArgDef, colors bool) string {
	name, prefix := a.Long, "-"
	if short {
		name = a.Short
	} else if a.TakesValue {
		prefix = "--"
	}
	base := paint(prefix+name, colors, ansiYellow)
	switch {
	case !a.TakesValue:
		return base
	case short:
		return base + " " + a.ValueDoc
	}
	return base + "=" + a.ValueDoc
}
