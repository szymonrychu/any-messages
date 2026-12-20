package cli_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/szymonrychu/any-messages/internal/cli"
)

func TestCriticalExitCodeMapsErrorKinds(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"nil", nil, 0},
		{"config", &cli.ConfigError{Err: errors.New("bad")}, 78},
		{"wrapped config", fmt.Errorf("load: %w", &cli.ConfigError{Err: errors.New("bad")}), 78},
		{"usage", &cli.UsageError{Err: errors.New("bad flag")}, 2},
		{"other", errors.New("boom"), 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := cli.ExitCode(c.err); got != c.want {
				t.Errorf("ExitCode = %d, want %d", got, c.want)
			}
		})
	}
}
