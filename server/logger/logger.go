package logger

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"

	"github.com/google/uuid"
)

type Config struct {
	DataDir   string
	DevMode   bool
	LogLevel  string
	LogFormat string
	LogFile   string
}

// Init initializes the global slog logger.
// In production (DevMode=false), logs are written to dataDir/server.log.
// In development (DevMode=true), logs are written to stdout.
// Config.LogFile overrides the default file path.
//
// It returns the log file, which only appends until StartRotating is called
// on it — nil when logging to stdout. Init runs before the data-directory lock
// is taken, so that a server refused the lock can still say why in the same
// file; only the holder may rotate it.
func Init(cfg Config) *File {
	level := parseLevel(cfg.LogLevel)
	opts := &slog.HandlerOptions{Level: level}

	var w io.Writer = os.Stdout
	var file *File

	logFile := cfg.LogFile
	if logFile == "" && !cfg.DevMode && cfg.DataDir != "" {
		logFile = filepath.Join(cfg.DataDir, "server.log")
	}

	if logFile != "" {
		if err := os.MkdirAll(filepath.Dir(logFile), 0755); err != nil {
			slog.Error("failed to create log directory, using stdout only", "file", logFile, "error", err)
		} else {
			f, err := openFile(logFile)
			if err != nil {
				slog.Error("failed to open log file, using stdout only", "file", logFile, "error", err)
			} else {
				w, file = f, f
			}
		}
	}

	var handler slog.Handler
	if cfg.LogFormat == "json" {
		handler = slog.NewJSONHandler(w, opts)
	} else {
		handler = slog.NewTextHandler(w, opts)
	}

	log := slog.New(handler)
	if file != nil {
		file.report = reportThrough(log)
	}
	slog.SetDefault(log)
	return file
}

func parseLevel(s string) slog.Level {
	switch strings.ToLower(s) {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// NewRequestLogger creates a logger with a unique requestId for API handlers.
func NewRequestLogger() *slog.Logger {
	return slog.With("requestId", uuid.Must(uuid.NewV7()).String())
}

// LogPanic logs a recovered panic with stack trace to both slog and stderr.
// Use this in defer/recover blocks to ensure panics are visible to users.
func LogPanic(r any, msg string, attrs ...any) {
	stack := string(debug.Stack())
	slog.Error(msg, append(attrs, "error", r, "stack", stack)...)
	fmt.Fprintf(os.Stderr, "fatal: %s: %v\n%s", msg, r, stack)
}
