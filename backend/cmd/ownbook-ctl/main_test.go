package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveDataPath(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	xdg := filepath.Join(tmp, "xdg")
	ext := filepath.Join(tmp, "external", "apps")
	repo := filepath.Join(tmp, "repo")
	for _, d := range []string{home, xdg, ext, repo} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	got, err := resolveDataPathWithEnv(repo, ext, filepath.Join(tmp, "ignored"), home)
	if err != nil {
		t.Fatalf("explicit APP_DATA_ROOT: %v", err)
	}
	want := filepath.Join(ext, "ebook-reader", "pb_data")
	if got != want {
		t.Errorf("explicit APP_DATA_ROOT = %q, want %q", got, want)
	}

	got, err = resolveDataPathWithEnv(repo, "", xdg, home)
	if err != nil {
		t.Fatalf("XDG_DATA_HOME fallback: %v", err)
	}
	want = filepath.Join(xdg, "uzqw", "apps", "ebook-reader", "pb_data")
	if got != want {
		t.Errorf("XDG_DATA_HOME fallback = %q, want %q", got, want)
	}

	got, err = resolveDataPathWithEnv(repo, "", "", home)
	if err != nil {
		t.Fatalf("HOME fallback: %v", err)
	}
	want = filepath.Join(home, ".local", "share", "uzqw", "apps", "ebook-reader", "pb_data")
	if got != want {
		t.Errorf("HOME fallback = %q, want %q", got, want)
	}

	repoLink := filepath.Join(tmp, "repo-link")
	if err := os.Symlink(repo, repoLink); err != nil {
		t.Fatal(err)
	}

	rejected := []struct {
		name string
		root string
	}{
		{"relative path", "relative/path"},
		{"filesystem root", "/"},
		{"home directory", home},
		{"repository directory", repo},
		{"repository subdirectory", filepath.Join(repo, "sub")},
		{"repository symlink", repoLink},
	}
	for _, tc := range rejected {
		if p, err := resolveDataPathWithEnv(repo, tc.root, xdg, home); err == nil {
			t.Errorf("%s: expected error, got %q", tc.name, p)
		}
	}
}
