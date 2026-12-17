package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"
	"testing"
)

// cliCase is one invocation of run and what it should produce.
type cliCase struct {
	name       string
	args       []string
	wantErr    error // matched with errors.Is; nil means success
	wantAnyErr bool  // any non-usage error, e.g. a missing input directory
	wantStdout string
	wantStderr string
	// rejectStderr, when set, must not appear on stderr.
	rejectStderr string
}

func runCLICases(t *testing.T, tests []cliCase) {
	t.Helper()

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			err := run(t.Context(), tt.args, &stdout, &stderr)

			switch {
			case tt.wantAnyErr:
				if err == nil || errors.Is(err, errUsage) {
					t.Errorf("run(%q) error = %v, want a non-usage error", tt.args, err)
				}
			case tt.wantErr == nil:
				if err != nil {
					t.Errorf("run(%q) error = %v, want nil", tt.args, err)
				}
			default:
				if !errors.Is(err, tt.wantErr) {
					t.Errorf("run(%q) error = %v, want %v", tt.args, err, tt.wantErr)
				}
			}

			if !strings.Contains(stdout.String(), tt.wantStdout) {
				t.Errorf("stdout = %q, want it to contain %q", stdout.String(), tt.wantStdout)
			}

			if !strings.Contains(stderr.String(), tt.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr.String(), tt.wantStderr)
			}

			if tt.rejectStderr != "" && strings.Contains(stderr.String(), tt.rejectStderr) {
				t.Errorf("stderr = %q, want it not to contain %q", stderr.String(), tt.rejectStderr)
			}
		})
	}
}

func TestRun(t *testing.T) {
	t.Parallel()

	runCLICases(t, []cliCase{
		{
			name:       "help command prints usage",
			args:       []string{"help"},
			wantStdout: "Commands:",
		},
		{
			name:       "help flag prints usage",
			args:       []string{"-h"},
			wantStdout: "Commands:",
		},
		{
			name:       "version command prints version",
			args:       []string{"version"},
			wantStdout: "osm-tile-generator",
		},
		{
			name:       "version command prints repository url",
			args:       []string{"version"},
			wantStdout: "\n" + repoURL + "\n",
		},
		{
			name:       "unknown command is a usage error",
			args:       []string{"render"},
			wantErr:    errUsage,
			wantStderr: `unknown command "render"`,
		},
		{
			name:       "subcommand help returns ErrHelp",
			args:       []string{"generate", "-h"},
			wantErr:    flag.ErrHelp,
			wantStderr: "osm-tile-generator generate [flags]",
		},
	})
}

func TestExitStatus(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		err         error
		interrupted bool
		want        int
	}{
		{name: "success", want: exitOK},
		{name: "help", err: flag.ErrHelp, want: exitOK},
		{name: "usage error", err: fmt.Errorf("bad flag: %w", errUsage), want: exitUsage},
		{name: "runtime error", err: errors.New("disk full"), want: exitFailure},
		{
			name:        "interrupted",
			err:         fmt.Errorf("generating tiles: %w", context.Canceled),
			interrupted: true,
			want:        exitInterrupted,
		},
		{name: "clean shutdown after a signal", interrupted: true, want: exitOK},
		{
			name:        "runtime error during a signal",
			err:         errors.New("disk full"),
			interrupted: true,
			want:        exitFailure,
		},
		{
			name: "cancellation without a signal",
			err:  context.Canceled,
			want: exitFailure,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := exitStatus(tt.err, tt.interrupted); got != tt.want {
				t.Errorf("exitStatus(%v, %t) = %d, want %d", tt.err, tt.interrupted, got, tt.want)
			}
		})
	}
}
