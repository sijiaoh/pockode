package agent

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunStream(t *testing.T) {
	// The prompt goes in on stdin and is several lines long, which the command
	// line could not carry through the Windows .cmd wrapper at all.
	t.Run("hands the input over on stdin and each output line to onLine", func(t *testing.T) {
		t.Setenv(roleEnv, roleEcho)
		var lines []string
		stop := errors.New("seen enough")
		_, err := RunStream(context.Background(), slog.Default(), os.Args[0], "", nil, nil, "first\nsecond\n", nil, func(line []byte) error {
			lines = append(lines, string(line))
			if len(lines) == 2 {
				return stop
			}
			return nil
		})
		if !errors.Is(err, stop) {
			t.Fatalf("got %v, want onLine's error", err)
		}
		if strings.Join(lines, "|") != "first|second" {
			t.Errorf("lines = %q", lines)
		}
	})

	// A tool call has to stop the CLI then and there: waiting for it to finish
	// would let the call run.
	t.Run("an error from onLine kills the CLI rather than waiting for it", func(t *testing.T) {
		t.Setenv(roleEnv, roleEcho)
		start := time.Now()
		_, err := RunStream(context.Background(), slog.Default(), os.Args[0], "", nil, nil, "tool call\n", nil, func([]byte) error {
			return ErrOneShotToolUse
		})
		if !errors.Is(err, ErrOneShotToolUse) {
			t.Fatalf("got %v, want ErrOneShotToolUse", err)
		}
		if elapsed := time.Since(start); elapsed > leafLifetime/2 {
			t.Errorf("RunStream took %s, so the CLI was waited out rather than killed", elapsed)
		}
	})

	// What onStart refuses — a run whose record cannot be kept — must not
	// reach the model: the CLI is killed before it is handed the prompt.
	t.Run("an error from onStart kills the CLI before it reads its input", func(t *testing.T) {
		t.Setenv(roleEnv, roleEcho)
		received := filepath.Join(t.TempDir(), "stdin")
		t.Setenv(echoCopyEnv, received)
		refused := errors.New("cannot record")
		read := false
		started := false
		_, err := RunStream(context.Background(), slog.Default(), os.Args[0], "", nil, nil, "prompt\n", func() error {
			started = true
			return refused
		}, func([]byte) error {
			read = true
			return nil
		})
		if !errors.Is(err, refused) {
			t.Fatalf("got %v, want onStart's error", err)
		}
		if !started {
			t.Fatal("onStart was never called")
		}
		if read {
			t.Error("the CLI's output was read after onStart refused the run")
		}
		// The file is absent when the CLI was killed before it got that far.
		if got, err := os.ReadFile(received); err == nil && len(got) > 0 {
			t.Errorf("the CLI was handed %q after onStart refused the run", got)
		}
	})

	// The head of a cut line is not enough to tell a tool call by, so the run
	// stops rather than read past it.
	t.Run("a line too large to read stops the run", func(t *testing.T) {
		t.Setenv(roleEnv, roleEcho)
		read := 0
		_, err := RunStream(context.Background(), slog.Default(), os.Args[0], "", nil, nil, strings.Repeat("x", MaxLineBytes+1)+"\n", nil, func([]byte) error {
			read++
			return nil
		})
		var failed *OneShotFailedError
		if !errors.As(err, &failed) {
			t.Fatalf("got %v, want the run stopped as failed", err)
		}
		if read != 0 {
			t.Errorf("onLine was handed %d lines, want none", read)
		}
	})

	t.Run("gives up when ctx is done", func(t *testing.T) {
		t.Setenv(roleEnv, roleEcho)
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		_, err := RunStream(ctx, slog.Default(), os.Args[0], "", nil, nil, "", nil, func([]byte) error { return nil })
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("got %v, want the deadline", err)
		}
	})

	t.Run("a non-zero exit is a result carrying stderr", func(t *testing.T) {
		t.Setenv(roleEnv, roleFail)
		res, err := RunStream(context.Background(), slog.Default(), os.Args[0], "", nil, nil, "", nil, func([]byte) error { return nil })
		if err != nil {
			t.Fatalf("RunStream: %v", err)
		}
		if res.ExitCode != 3 || res.Stderr != "Logout failed: no network\n" {
			t.Errorf("got %+v", res)
		}
	})
}

// Only the tail of stderr is kept: the CLI's account of why it failed is at
// the end, and a chatty CLI must not be held in memory whole.
func TestTailBuffer(t *testing.T) {
	tail := tailBuffer{max: 8}
	for _, chunk := range []string{"0123", "456789", "abc"} {
		if _, err := tail.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	if got := string(tail.buf); got != "56789abc" {
		t.Errorf("tail = %q, want %q", got, "56789abc")
	}
}
