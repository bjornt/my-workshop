// Package gpgenv provides a throwaway GPG key for tests that need to sign
// commits. It follows the gitenv pattern: real tools, no mocks.
package gpgenv

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// NewKey creates a throwaway GPG key in a temporary GNUPGHOME and configures
// repo to use it. It skips the test when gpg is not installed.
func NewKey(t *testing.T, repo string) {
	t.Helper()
	if _, err := exec.LookPath("gpg"); err != nil {
		t.Skip("gpg not found in PATH")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GNUPGHOME", dir)

	cmd := exec.Command("gpg", "--batch", "--pinentry-mode", "loopback", "--passphrase-fd", "0",
		"--quick-generate-key", "Test User <test@example.com>", "ed25519", "sign", "never")
	cmd.Stdin = strings.NewReader("")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("gpg key generation failed: %v\n%s", err, out)
	}

	for _, args := range [][]string{
		{"config", "user.signingkey", "test@example.com"},
		{"config", "user.name", "Test User"},
		{"config", "user.email", "test@example.com"},
	} {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
}
