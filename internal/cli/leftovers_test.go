package cli_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The repository started as a copy of another project. Nothing but the places
// that say so may still name it or the parts that were cut out.
func TestNoLeftovers(t *testing.T) {
	root := filepath.Join("..", "..")
	cmd := exec.Command("git", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	// This file lists the words, so it is exempt.
	words := []string{"skill", "oidc" + "session", "ui" + "_sessions", "catalog" + "ue", "views" + ".listen"}
	allowed := map[string]bool{"CHANGELOG.md": true, "MEMORY.md": true, "internal/cli/leftovers_test.go": true}
	for _, name := range bytes.Split(bytes.TrimRight(out, "\x00"), []byte{0}) {
		rel := string(name)
		if rel == "" || allowed[rel] {
			continue
		}
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			continue // deleted in the working tree, or a submodule
		}
		for _, w := range words {
			if strings.Contains(strings.ToLower(string(b)), strings.ToLower(w)) {
				t.Errorf("%s still contains %q", rel, w)
			}
		}
	}
}
