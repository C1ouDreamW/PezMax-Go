package assistant

import (
	"testing"
)

func TestWorkspaceMigrationAddsMissingColumnAndIsIdempotent(t *testing.T) {
	conn := newFakeConn()
	conn.missingWorkspace = true
	for attempt := 0; attempt < 2; attempt++ {
		if err := EnsureSchema(conn); err != nil {
			t.Fatalf("EnsureSchema attempt %d: %v", attempt+1, err)
		}
	}
	executed, _ := conn.snapshot()
	alterCount := 0
	for _, statement := range executed {
		if statement == "E:"+WorkspaceMigration {
			alterCount++
		}
	}
	if alterCount != 1 {
		t.Fatalf("workspace migration ran %d times, want exactly once", alterCount)
	}
	if conn.missingWorkspace {
		t.Fatal("workspace column is still missing after migration")
	}
}
