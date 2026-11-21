package sandbox

import (
	"strings"
	"testing"

	"github.com/bjornt/my-workshop/internal/testsupport/gitenv"
)

func TestBaseRefOfClassification(t *testing.T) {
	p, _ := newProject(t, true)
	gitenv.CommitFile(t, ".", "README.md", "hi\n")
	gitenv.RunGit(t, ".", "tag", "v1")
	sha := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "HEAD"))

	for _, tc := range []struct{ from, want string }{
		{"HEAD", "main"},
		{"main", "main"},
		{"refs/heads/main", "main"},
		{"v1", ""},
		{sha, ""},
		{"HEAD~1", ""},
		{"-x", ""},
	} {
		if got := baseRefOf(p.Repo, tc.from); got != tc.want {
			t.Fatalf("baseRefOf(%q) = %q, want %q", tc.from, got, tc.want)
		}
	}

	addOrigin(t)
	for _, tc := range []struct{ from, want string }{
		{"origin/main", "origin/main"},
		{"refs/remotes/origin/main", "origin/main"},
	} {
		if got := baseRefOf(p.Repo, tc.from); got != tc.want {
			t.Fatalf("baseRefOf(%q) with origin = %q, want %q", tc.from, got, tc.want)
		}
	}
}
