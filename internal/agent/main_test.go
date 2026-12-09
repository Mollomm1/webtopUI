package agent

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHealthcheck(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("WEBTOPUI_AGENT_STATE_DIR", dir)
	if Healthcheck() == 0 {
		t.Fatal("healthy before any heartbeat")
	}
	f := filepath.Join(dir, healthFile)
	if err := os.WriteFile(f, []byte("now\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if Healthcheck() != 0 {
		t.Fatal("unhealthy right after a heartbeat")
	}
	old := time.Now().Add(-healthMaxAge - time.Minute)
	if err := os.Chtimes(f, old, old); err != nil {
		t.Fatal(err)
	}
	if Healthcheck() == 0 {
		t.Fatal("healthy with a stale heartbeat")
	}
}
