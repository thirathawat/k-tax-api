// Package pgtest isolates PostgreSQL configuration in unit tests.
package pgtest

import (
	"os"
	"strings"
	"testing"
)

// IsolateEnvironment hides local pgx settings for the duration of a parser
// test. Live database tests must retain their configured trust roots.
func IsolateEnvironment(t *testing.T) {
	t.Helper()
	profile := t.TempDir()
	t.Setenv("HOME", profile)
	t.Setenv("APPDATA", profile)
	t.Setenv("USERPROFILE", profile)

	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(strings.ToUpper(name), "PG") {
			continue
		}

		// Setenv restores the previous value at cleanup. pgx distinguishes
		// an absent PGSSLCERTMODE from an explicitly empty value.
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatalf("Unsetenv(%q): %v", name, err)
		}
	}
}
