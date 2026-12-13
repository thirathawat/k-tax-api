package pgtest

import (
	"os"
	"testing"
)

func TestIsolateEnvironment(t *testing.T) {
	// pgx discovers per-user files under different roots on Unix and Windows.
	roots := []string{"HOME", "APPDATA", "USERPROFILE"}
	profile := t.TempDir()
	for _, name := range roots {
		t.Setenv(name, profile)
	}
	t.Setenv("PGSSLCERTMODE", "require")
	t.Setenv("PgPort", "invalid")

	t.Run("isolated", func(t *testing.T) {
		IsolateEnvironment(t)
		for _, name := range roots {
			if root := os.Getenv(name); root == profile {
				t.Errorf("IsolateEnvironment() retained the user profile in %s", name)
			}
		}
		for _, name := range []string{"PGSSLCERTMODE", "PgPort"} {
			if _, set := os.LookupEnv(name); set {
				t.Errorf("IsolateEnvironment() left %s set", name)
			}
		}
	})

	for _, name := range roots {
		if os.Getenv(name) != profile {
			t.Errorf("IsolateEnvironment() cleanup did not restore %s", name)
		}
	}
	if got := os.Getenv("PgPort"); got != "invalid" {
		t.Errorf("IsolateEnvironment() cleanup restored PgPort=%q, want invalid", got)
	}
	if mode := os.Getenv("PGSSLCERTMODE"); mode != "require" {
		t.Errorf("IsolateEnvironment() cleanup restored PGSSLCERTMODE=%q, want require", mode)
	}
}
