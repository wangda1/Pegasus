// Package log provides a thin wrapper over log/slog so every component logs
// with a consistent, structured, component-tagged format. Observability is a
// first-class concern of the design, so all subsystems share this logger.
package log

import (
	"context"
	"log/slog"
	"os"
)

// Logger is the structured logger used across the agent.
type Logger struct {
	*slog.Logger
}

// New builds a text logger writing to stderr. When verbose is true the level
// is Debug, otherwise Info.
func New(verbose bool) *Logger {
	level := slog.LevelInfo
	if verbose {
		level = slog.LevelDebug
	}
	h := slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: level,
		// Drop the default timestamp key noise; keep it compact for a CLI.
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey {
				return slog.Attr{}
			}
			return a
		},
	})
	return &Logger{Logger: slog.New(h)}
}

// Component returns a child logger tagged with a component name.
func (l *Logger) Component(name string) *Logger {
	return &Logger{Logger: l.With(slog.String("component", name))}
}

// Discard returns a logger that drops everything, useful in tests.
func Discard() *Logger {
	h := slog.NewTextHandler(os.NewFile(0, os.DevNull), &slog.HandlerOptions{Level: slog.LevelError})
	return &Logger{Logger: slog.New(h)}
}

// Ctx is a placeholder for future context propagation; kept for API symmetry.
func (l *Logger) Ctx(_ context.Context) *Logger { return l }
