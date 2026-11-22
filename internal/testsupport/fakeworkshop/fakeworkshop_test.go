package fakeworkshop

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestShellRecordsAndRequiresReady(t *testing.T) {
	root := New()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "workshop.yaml"), []byte("name: dev\nbase: ubuntu@24.04\nsdks:\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	child := root.Project(dir)

	if err := child.Shell(); err == nil {
		t.Fatal("Shell on an Off project child should fail")
	} else if err.Error() != `cannot exec command in "dev": not running` {
		t.Fatalf("error = %q, want the not-running message", err)
	}
	if !slices.Contains(child.Ops(), "shell") {
		t.Fatalf("the shell call should be recorded, ops = %v", child.Ops())
	}

	child.State = "Ready"
	if err := child.Shell(); err != nil {
		t.Fatalf("Shell on a Ready project child: %v", err)
	}
}

func TestShellOnRootFakeIsANoop(t *testing.T) {
	f := New()
	if err := f.Shell(); err != nil {
		t.Fatalf("Shell on the root fake: %v", err)
	}
	if !slices.Contains(f.Ops(), "shell") {
		t.Fatalf("the shell call should be recorded, ops = %v", f.Ops())
	}
}
