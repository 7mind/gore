package roles

import (
	"fmt"
	"io"
	"log/slog"
	"strings"
)

// The levels that log/slog does not name.
const (
	levelTrace    = slog.LevelDebug - 4
	levelCritical = slog.LevelError + 4
)

var levels = []struct {
	name  string
	level slog.Level
}{
	{"trace", levelTrace}, {"debug", slog.LevelDebug}, {"info", slog.LevelInfo},
	{"warn", slog.LevelWarn}, {"error", slog.LevelError}, {"critical", levelCritical},
}

func parseLevel(s string) (slog.Level, error) {
	names := make([]string, len(levels))
	for i, l := range levels {
		if strings.EqualFold(s, l.name) {
			return l.level, nil
		}
		names[i] = l.name
	}
	return 0, fmt.Errorf("unknown log level %q (levels: %s)", s, strings.Join(names, ", "))
}

func parseFormat(s string) (json bool, err error) {
	switch strings.ToLower(s) {
	case "text":
		return false, nil
	case "json":
		return true, nil
	}
	return false, fmt.Errorf("unknown log format %q (formats: text, json)", s)
}

// newLogger builds the logger of the launcher, which the application gets as its default
// *slog.Logger.
func newLogger(w io.Writer, level slog.Level, json bool) *slog.Logger {
	options := &slog.HandlerOptions{
		Level: level,
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if len(groups) == 0 && a.Key == slog.LevelKey {
				switch l, _ := a.Value.Any().(slog.Level); l {
				case levelTrace:
					a.Value = slog.StringValue("TRACE")
				case levelCritical:
					a.Value = slog.StringValue("CRITICAL")
				}
			}
			return a
		},
	}
	if json {
		return slog.New(slog.NewJSONHandler(w, options))
	}
	return slog.New(slog.NewTextHandler(w, options))
}
