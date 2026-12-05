package main

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func main() {
	args := os.Args[1:]
	if len(args) > 0 && args[0] != "serve" {
		if err := execCommand(args[0], args); err != nil {
			fmt.Fprintf(os.Stderr, "ownbook-entrypoint: %v\n", err)
			os.Exit(1)
		}
		return
	}
	if len(args) > 0 && args[0] == "serve" {
		args = args[1:]
	}

	host := envOr("POCKETBASE_HOST", "0.0.0.0")
	port := envOr("POCKETBASE_PORT", "18093")
	dataDir := envOr("POCKETBASE_DATA_DIR", "/app/pb_data")
	publicDir := envOr("PUBLIC_DIR", "/app/dist")
	tmpDir := envOr("TMPDIR", filepath.Join(dataDir, "tmp"))
	pbBin := envOr("PB_BIN", "/usr/local/bin/ebook-pocketbase")

	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "ownbook-entrypoint: mkdir %s: %v\n", dataDir, err)
		os.Exit(1)
	}
	if err := os.MkdirAll(tmpDir, 0o777); err != nil {
		fmt.Fprintf(os.Stderr, "ownbook-entrypoint: mkdir %s: %v\n", tmpDir, err)
		os.Exit(1)
	}

	overlayFrontend := envOr("PB_FRONTEND_DIR", filepath.Join(dataDir, "deploy", "frontend"))
	overlayBackend := envOr("PB_BACKEND_BIN", filepath.Join(dataDir, "deploy", "backend", "ebook-pocketbase"))
	if isDir(overlayFrontend) && isFile(overlayBackend) {
		publicDir = overlayFrontend
		pbBin = overlayBackend
		_ = os.Chmod(pbBin, 0o755)
	}

	_ = os.Setenv("TMPDIR", tmpDir)
	_ = os.Setenv("PUBLIC_DIR", publicDir)

	argv := append([]string{
		pbBin,
		"serve",
		"--http=" + host + ":" + port,
		"--dir=" + dataDir,
	}, args...)

	if err := syscall.Exec(pbBin, argv, os.Environ()); err != nil {
		fmt.Fprintf(os.Stderr, "ownbook-entrypoint: exec %s: %v\n", pbBin, err)
		os.Exit(1)
	}
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func isFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func execCommand(bin string, argv []string) error {
	path, err := lookPath(bin)
	if err != nil {
		return err
	}
	return syscall.Exec(path, argv, os.Environ())
}

func lookPath(file string) (string, error) {
	if filepath.IsAbs(file) || filepath.Base(file) != file {
		return file, nil
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			dir = "."
		}
		candidate := filepath.Join(dir, file)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("executable %q not found in PATH", file)
}
