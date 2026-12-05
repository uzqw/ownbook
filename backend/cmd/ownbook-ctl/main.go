package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(0)
	}
	cmd := os.Args[1]
	args := os.Args[2:]

	repoRoot, err := findRepoRoot()
	if err != nil {
		fatalf("%v", err)
	}
	loadDotEnv(filepath.Join(repoRoot, ".env"))

	var runErr error
	switch cmd {
	case "help", "-h", "--help":
		printUsage()
	case "setup":
		runErr = cmdSetup(repoRoot)
	case "doctor":
		mode := "runtime"
		for _, a := range args {
			if strings.HasPrefix(a, "--mode=") {
				mode = strings.TrimPrefix(a, "--mode=")
			} else if a == "ci" || a == "runtime" {
				mode = a
			}
		}
		runErr = cmdDoctor(repoRoot, mode)
	case "dev":
		runErr = cmdDev(repoRoot)
	case "status":
		runErr = cmdStatus()
	case "fmt":
		runErr = cmdFmt(repoRoot, false)
	case "fmt-check":
		runErr = cmdFmt(repoRoot, true)
	case "lint":
		runErr = cmdLint(repoRoot)
	case "typecheck":
		runErr = runCmd(repoRoot, nil, "npm", "run", "typecheck")
	case "test":
		runErr = cmdTest(repoRoot)
	case "build":
		runErr = cmdBuild(repoRoot)
	case "config":
		runErr = cmdValidateConfig(repoRoot)
	case "check":
		runErr = cmdCheck(repoRoot)
	case "resolve-data-path":
		p, err := resolveDataPath(repoRoot)
		if err != nil {
			fatalf("DATA_PATH_ERROR %v", err)
		}
		fmt.Println(p)
	case "deploy":
		runErr = cmdDeployStandalone(repoRoot)
	case "deploy-image":
		runErr = cmdDeployPlatformImage(repoRoot)
	case "deploy-down":
		runErr = cmdDeployPlatformDown(repoRoot)
	case "deploy-logs":
		runErr = cmdDeployPlatformLogs(repoRoot, args)
	case "clean":
		runErr = cmdClean(repoRoot)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", cmd)
		printUsage()
		os.Exit(2)
	}

	if runErr != nil {
		fatalf("%v", runErr)
	}
}

func printUsage() {
	fmt.Print(`ownbook-ctl — native Go developer & ops CLI for ownbook

Usage:
  go run ./cmd/ownbook-ctl <command> [args]

Commands:
  setup              Install npm and Go dependencies and create .env if missing
  doctor [ci|runtime] Check toolchain and runtime prerequisites
  dev                Run Vite frontend and PocketBase Go backend together
  status             Probe local frontend and backend health endpoints
  fmt                Format frontend, YAML/docs, and Go sources
  fmt-check          Verify formatting without modifying files
  lint               Run ESLint and go vet
  typecheck          Run vue-tsc type checking
  test               Run frontend (Vitest) and backend (Go) test suites
  build              Build production frontend and backend artifacts
  config             Validate platform manifest, Caddyfile, and Compose config
  check              Run all CI checks in order
  resolve-data-path  Print canonical persistent PocketBase data path
  deploy             Build and start standalone Docker Compose stack
  deploy-image       Build and start platform observability Compose stack
  deploy-down        Stop platform Compose stack without deleting data
  deploy-logs        Tail platform Compose logs (--follow)
  clean              Remove regenerable build outputs and caches
`)
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}

func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if fileExists(filepath.Join(dir, "package.json")) && fileExists(filepath.Join(dir, "compose.yaml")) {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("could not locate repository root (package.json + compose.yaml)")
		}
		dir = parent
	}
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		k := strings.TrimSpace(line[:eq])
		v := strings.TrimSpace(line[eq+1:])
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		if _, exists := os.LookupEnv(k); !exists {
			_ = os.Setenv(k, v)
		}
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func runCmd(dir string, extraEnv []string, name string, args ...string) error {
	c := exec.Command(name, args...)
	c.Dir = dir
	c.Stdin = os.Stdin
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	if len(extraEnv) > 0 {
		c.Env = append(os.Environ(), extraEnv...)
	}
	return c.Run()
}

func ensureEnvFile(repoRoot string) error {
	envPath := filepath.Join(repoRoot, ".env")
	if fileExists(envPath) {
		fmt.Println("setup: .env exists, leaving it untouched")
		return nil
	}
	src, err := os.ReadFile(filepath.Join(repoRoot, ".env.example"))
	if err != nil {
		return err
	}
	if err := os.WriteFile(envPath, src, 0o600); err != nil {
		return err
	}
	fmt.Println("setup: created .env; review all credentials before deployment")
	return nil
}

func cmdSetup(repoRoot string) error {
	if err := ensureEnvFile(repoRoot); err != nil {
		return err
	}
	if err := runCmd(repoRoot, nil, "npm", "ci"); err != nil {
		return err
	}
	return runCmd(filepath.Join(repoRoot, "backend"), nil, "go", "mod", "download")
}

func cmdDoctor(repoRoot, mode string) error {
	if mode != "ci" && mode != "runtime" {
		return fmt.Errorf("invalid doctor mode %q (expected ci or runtime)", mode)
	}
	for _, bin := range []string{"node", "npm", "go", "docker"} {
		if _, err := exec.LookPath(bin); err != nil {
			return fmt.Errorf("DEPENDENCY_MISSING command=%s", bin)
		}
	}
	if err := exec.Command("docker", "compose", "version").Run(); err != nil {
		return errors.New("DEPENDENCY_MISSING command=docker-compose-v2")
	}
	if !fileExists(filepath.Join(repoRoot, "node_modules")) {
		return errors.New("DEPENDENCY_MISSING path=node_modules run=make-setup")
	}
	if mode == "ci" {
		fmt.Println("OK mode=ci")
		return nil
	}
	if err := exec.Command("docker", "info").Run(); err != nil {
		return errors.New("DEPENDENCY_MISSING service=docker-daemon")
	}
	dataPath, err := resolveDataPath(repoRoot)
	if err != nil {
		return err
	}
	probe := dataPath
	for !fileExists(probe) {
		parent := filepath.Dir(probe)
		if parent == probe {
			break
		}
		probe = parent
	}
	info, err := os.Stat(probe)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("DEPENDENCY_MISSING writable-data-parent=%s", probe)
	}
	fmt.Printf("OK mode=runtime data=%s\n", dataPath)
	return nil
}

func cmdDev(repoRoot string) error {
	if err := ensureEnvFile(repoRoot); err != nil {
		return err
	}
	backendDir := filepath.Join(repoRoot, "backend")
	if err := runCmd(backendDir, []string{"CGO_ENABLED=0", "GOOS=linux"}, "go", "build", "-tags", "nocgo", "-o", "ebook-pocketbase", "./cmd/ebook-pocketbase"); err != nil {
		return err
	}

	host := envOr("POCKETBASE_HOST", "127.0.0.1")
	port := envOr("POCKETBASE_PORT", "8090")
	dataDir := envOr("POCKETBASE_DATA_DIR", filepath.Join(repoRoot, ".local", "pb_data"))
	if strings.HasPrefix(dataDir, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			dataDir = filepath.Join(home, dataDir[2:])
		}
	}

	fe := exec.Command("npm", "run", "dev")
	fe.Dir = repoRoot
	fe.Stdout = os.Stdout
	fe.Stderr = os.Stderr

	be := exec.Command(filepath.Join(backendDir, "ebook-pocketbase"),
		"serve",
		"--http="+host+":"+port,
		"--dir", dataDir,
		"--hooksDir", filepath.Join(repoRoot, "pb_hooks"),
	)
	be.Dir = backendDir
	be.Env = append(os.Environ(), "PUBLIC_DIR="+filepath.Join(repoRoot, "dist"))
	be.Stdout = os.Stdout
	be.Stderr = os.Stderr

	if err := fe.Start(); err != nil {
		return err
	}
	if err := be.Start(); err != nil {
		_ = fe.Process.Kill()
		return err
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	var wg sync.WaitGroup
	errCh := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		errCh <- fe.Wait()
	}()
	go func() {
		defer wg.Done()
		errCh <- be.Wait()
	}()

	select {
	case <-sigCh:
		_ = fe.Process.Signal(syscall.SIGTERM)
		_ = be.Process.Signal(syscall.SIGTERM)
		wg.Wait()
		return nil
	case err := <-errCh:
		_ = fe.Process.Signal(syscall.SIGTERM)
		_ = be.Process.Signal(syscall.SIGTERM)
		wg.Wait()
		return err
	}
}

func cmdStatus() error {
	client := &http.Client{Timeout: 3 * time.Second}
	frontendURL := fmt.Sprintf("http://%s:%s", envOr("FRONTEND_HOST", "127.0.0.1"), envOr("FRONTEND_PORT", "5173"))
	backendURL := fmt.Sprintf("http://%s:%s/api/health", envOr("POCKETBASE_HOST", "127.0.0.1"), envOr("POCKETBASE_PORT", "8090"))

	var failed bool
	for _, item := range []struct{ label, url string }{
		{"frontend", frontendURL},
		{"backend", backendURL},
	} {
		fmt.Printf("%s: %s\n", item.label, item.url)
		resp, err := client.Get(item.url)
		if err != nil || resp.StatusCode >= 400 {
			failed = true
			if err != nil {
				fmt.Fprintf(os.Stderr, "  down: %v\n", err)
			} else {
				fmt.Fprintf(os.Stderr, "  status: %d\n", resp.StatusCode)
			}
		}
		if resp != nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
	}
	if failed {
		return errors.New("one or more local services are unreachable")
	}
	return nil
}

func cmdFmt(repoRoot string, checkOnly bool) error {
	npmScript := "format"
	if checkOnly {
		npmScript = "format:check"
	}
	if err := runCmd(repoRoot, nil, "npm", "run", npmScript); err != nil {
		return err
	}
	if checkOnly {
		out, err := exec.Command("gofmt", "-l", filepath.Join(repoRoot, "backend")).Output()
		if err != nil {
			return err
		}
		if trimmed := strings.TrimSpace(string(out)); trimmed != "" {
			return fmt.Errorf("GOFMT_REQUIRED\n%s", trimmed)
		}
		return nil
	}
	return runCmd(repoRoot, nil, "gofmt", "-w", "backend")
}

func cmdLint(repoRoot string) error {
	if err := runCmd(repoRoot, nil, "npm", "run", "lint"); err != nil {
		return err
	}
	return runCmd(filepath.Join(repoRoot, "backend"), nil, "go", "vet", "./...")
}

func cmdTest(repoRoot string) error {
	if err := runCmd(repoRoot, nil, "npm", "test"); err != nil {
		return err
	}
	return runCmd(filepath.Join(repoRoot, "backend"), nil, "go", "test", "./...")
}

func cmdBuild(repoRoot string) error {
	if err := runCmd(repoRoot, nil, "npm", "run", "build"); err != nil {
		return err
	}
	cacheDir := filepath.Join(repoRoot, ".local", "go-build-cache")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return err
	}
	return runCmd(
		filepath.Join(repoRoot, "backend"),
		[]string{"GOCACHE=" + cacheDir, "CGO_ENABLED=0", "GOOS=linux"},
		"go", "build", "-tags", "nocgo", "-o", "ebook-pocketbase", "./cmd/ebook-pocketbase",
	)
}

func cmdCheck(repoRoot string) error {
	steps := []struct {
		name string
		fn   func() error
	}{
		{"doctor", func() error { return cmdDoctor(repoRoot, "ci") }},
		{"fmt-check", func() error { return cmdFmt(repoRoot, true) }},
		{"lint", func() error { return cmdLint(repoRoot) }},
		{"typecheck", func() error { return runCmd(repoRoot, nil, "npm", "run", "typecheck") }},
		{"test", func() error { return cmdTest(repoRoot) }},
		{"build", func() error { return cmdBuild(repoRoot) }},
		{"config", func() error { return cmdValidateConfig(repoRoot) }},
	}
	for _, step := range steps {
		fmt.Printf("==> %s\n", step.name)
		if err := step.fn(); err != nil {
			return fmt.Errorf("%s: %w", step.name, err)
		}
	}
	return nil
}

// resolveDataPath resolves the host persistent PocketBase data path while
// rejecting relative, filesystem-root, home-root, and in-repo directories.
func resolveDataPath(repoRoot string) (string, error) {
	return resolveDataPathWithEnv(repoRoot, os.Getenv("APP_DATA_ROOT"), os.Getenv("XDG_DATA_HOME"), os.Getenv("HOME"))
}

func resolveDataPathWithEnv(repoRoot, appDataRoot, xdgDataHome, home string) (string, error) {
	if appDataRoot == "" {
		if home == "" {
			return "", errors.New("HOME is required when APP_DATA_ROOT is unset")
		}
		if xdgDataHome == "" {
			xdgDataHome = filepath.Join(home, ".local", "share")
		}
		appDataRoot = filepath.Join(xdgDataHome, "uzqw", "apps")
	}
	if !filepath.IsAbs(appDataRoot) {
		return "", errors.New("APP_DATA_ROOT must be absolute")
	}
	canonicalRoot, err := canonicalizePath(appDataRoot)
	if err != nil {
		return "", err
	}
	canonicalRepo, err := canonicalizePath(repoRoot)
	if err != nil {
		return "", err
	}
	if canonicalRoot == "/" {
		return "", errors.New("APP_DATA_ROOT cannot be the filesystem root")
	}
	if canonicalRoot == canonicalRepo || strings.HasPrefix(canonicalRoot, canonicalRepo+string(filepath.Separator)) {
		return "", errors.New("APP_DATA_ROOT cannot be inside the repository")
	}
	if home != "" {
		if canonicalHome, err := canonicalizePath(home); err == nil && canonicalRoot == canonicalHome {
			return "", errors.New("APP_DATA_ROOT cannot be the home directory")
		}
	}
	return filepath.Join(canonicalRoot, "ebook-reader", "pb_data"), nil
}

// canonicalizePath resolves symlinks along the longest existing prefix of p,
// mirroring `realpath -m`.
func canonicalizePath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	clean := filepath.Clean(abs)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return resolved, nil
	}
	var tail []string
	cur := clean
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean, nil
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			parts := append([]string{resolved}, tail...)
			return filepath.Join(parts...), nil
		}
	}
}

func cmdValidateConfig(repoRoot string) error {
	manifestBytes, err := os.ReadFile(filepath.Join(repoRoot, "ops", "platform", "app.yaml"))
	if err != nil {
		return fmt.Errorf("read app.yaml: %w", err)
	}
	manifest := string(manifestBytes)
	for _, needle := range []string{
		"apiVersion: platform.uzqw/v1",
		"kind: Application",
		"id: ownbook",
		"workflow: .github/workflows/ci.yml",
		"composeService: ownbook",
		"dnsName: ownbook",
		"port: 18093",
		"path: /api/health",
		"uzqw.app: ownbook",
		"path: ${APP_DATA_ROOT}/ebook-reader/pb_data",
	} {
		if !strings.Contains(manifest, needle) {
			return fmt.Errorf("app.yaml missing expected entry %q", needle)
		}
	}

	if !fileExists(filepath.Join(repoRoot, ".github", "workflows", "ci.yml")) {
		return errors.New("missing .github/workflows/ci.yml")
	}

	caddyBytes, err := os.ReadFile(filepath.Join(repoRoot, "ops", "platform", "Caddyfile"))
	if err != nil {
		return fmt.Errorf("read Caddyfile: %w", err)
	}
	caddy := string(caddyBytes)
	if !strings.Contains(caddy, "https://${PLATFORM_HOST}:18094") {
		return errors.New("Caddy listener claim mismatch")
	}
	if !strings.Contains(caddy, "reverse_proxy ownbook:18093") {
		return errors.New("Caddy upstream mismatch")
	}
	if strings.Contains(caddy, "cicd-uzqw") {
		return errors.New("Caddy source references cicd repository")
	}
	if regexp.MustCompile(`\b10(?:\.\d{1,3}){3}\b`).MatchString(caddy) {
		return errors.New("Caddy source contains a fixed host IP")
	}

	entryBytes, err := os.ReadFile(filepath.Join(repoRoot, "backend", "cmd", "ownbook-entrypoint", "main.go"))
	if err != nil {
		return fmt.Errorf("read ownbook-entrypoint: %w", err)
	}
	entry := string(entryBytes)
	for _, needle := range []string{"PB_FRONTEND_DIR", "PB_BACKEND_BIN", "PUBLIC_DIR", "PB_BIN"} {
		if !strings.Contains(entry, needle) {
			return fmt.Errorf("ownbook-entrypoint missing %q", needle)
		}
	}

	fixtureDataPath := filepath.Join(os.TempDir(), "ownbook-config-check", "pb_data")
	fixtureCachePath := filepath.Join(os.TempDir(), "ownbook-config-check", "docker-build-cache")
	composeCmd := exec.Command(
		"docker", "compose",
		"-p", "ownbook",
		"-f", "compose.yaml",
		"-f", "compose.build.yaml",
		"-f", "compose.observability.yaml",
		"config", "--format", "json",
	)
	composeCmd.Dir = repoRoot
	composeCmd.Env = append(os.Environ(),
		"DOCKER_PB_DATA_PATH="+fixtureDataPath,
		"DOCKER_BUILDER_CACHE_PATH="+fixtureCachePath,
	)
	var stdout, stderr bytes.Buffer
	composeCmd.Stdout = &stdout
	composeCmd.Stderr = &stderr
	if err := composeCmd.Run(); err != nil {
		return fmt.Errorf("docker compose config failed: %s", strings.TrimSpace(stderr.String()))
	}

	var parsed struct {
		Services map[string]struct {
			ContainerName string            `json:"container_name"`
			Labels        map[string]string `json:"labels"`
			Networks      map[string]any    `json:"networks"`
			Volumes       []struct {
				Type   string `json:"type"`
				Source string `json:"source"`
				Target string `json:"target"`
			} `json:"volumes"`
		} `json:"services"`
		Networks map[string]struct {
			External bool `json:"external"`
		} `json:"networks"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
		return fmt.Errorf("decode compose JSON: %w", err)
	}
	svc, ok := parsed.Services["ownbook"]
	if !ok {
		return errors.New("compose service ownbook is required")
	}
	if svc.ContainerName != "" {
		return errors.New("compose must not set container_name")
	}
	if _, ok := svc.Networks["cicd-observability"]; !ok {
		return errors.New("compose service must join cicd-observability")
	}
	if !parsed.Networks["cicd-observability"].External {
		return errors.New("compose network cicd-observability must be external")
	}
	if svc.Labels["uzqw.observe"] != "true" || svc.Labels["uzqw.app"] != "ownbook" {
		return errors.New("compose observability labels mismatch")
	}
	var foundData, foundCache bool
	for _, v := range svc.Volumes {
		if v.Target == "/app/pb_data" && v.Type == "bind" && v.Source == fixtureDataPath {
			foundData = true
		}
		if v.Target == "/pi-build-cache" && v.Type == "bind" && v.Source == fixtureCachePath {
			foundCache = true
		}
	}
	if !foundData || !foundCache {
		return errors.New("compose bind mount validation failed")
	}

	fmt.Println("PASS config validation")
	return nil
}

func prepareDeployDirs(repoRoot string) (dataPath, cachePath string, err error) {
	dataPath, err = resolveDataPath(repoRoot)
	if err != nil {
		return "", "", err
	}
	cachePath = envOr("DOCKER_BUILDER_CACHE_PATH", filepath.Join(filepath.Dir(dataPath), "docker-build-cache"))
	if err := os.MkdirAll(filepath.Join(dataPath, "tmp"), 0o777); err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(cachePath, 0o750); err != nil {
		return "", "", err
	}
	_ = os.Chmod(dataPath, 0o750)
	_ = os.Chmod(filepath.Join(dataPath, "tmp"), 0o1777)
	return dataPath, cachePath, nil
}

func cmdDeployStandalone(repoRoot string) error {
	if err := ensureEnvFile(repoRoot); err != nil {
		return err
	}
	dataPath, cachePath, err := prepareDeployDirs(repoRoot)
	if err != nil {
		return err
	}
	return runCmd(repoRoot, []string{
		"DOCKER_PB_DATA_PATH=" + dataPath,
		"DOCKER_BUILDER_CACHE_PATH=" + cachePath,
	}, "docker", "compose", "-p", "ownbook", "-f", "compose.yaml", "-f", "compose.build.yaml", "up", "-d", "--build")
}

func cmdDeployPlatformImage(repoRoot string) error {
	dataPath, cachePath, err := prepareDeployDirs(repoRoot)
	if err != nil {
		return err
	}
	if err := exec.Command("docker", "network", "inspect", "cicd-observability").Run(); err != nil {
		return errors.New("DEPENDENCY_MISSING network=cicd-observability")
	}
	env := []string{"DOCKER_PB_DATA_PATH=" + dataPath, "DOCKER_BUILDER_CACHE_PATH=" + cachePath}
	return runCmd(repoRoot, env,
		"docker", "compose", "-p", "ownbook",
		"-f", "compose.yaml", "-f", "compose.build.yaml", "-f", "compose.observability.yaml",
		"up", "-d", "--build", "--force-recreate",
	)
}

func cmdDeployPlatformDown(repoRoot string) error {
	dataPath, cachePath, err := prepareDeployDirs(repoRoot)
	if err != nil {
		return err
	}
	env := []string{"DOCKER_PB_DATA_PATH=" + dataPath, "DOCKER_BUILDER_CACHE_PATH=" + cachePath}
	return runCmd(repoRoot, env,
		"docker", "compose", "-p", "ownbook",
		"-f", "compose.yaml", "-f", "compose.build.yaml", "-f", "compose.observability.yaml",
		"down",
	)
}

func cmdDeployPlatformLogs(repoRoot string, args []string) error {
	dataPath, cachePath, err := prepareDeployDirs(repoRoot)
	if err != nil {
		return err
	}
	cmdArgs := []string{
		"compose", "-p", "ownbook",
		"-f", "compose.yaml", "-f", "compose.build.yaml", "-f", "compose.observability.yaml",
		"logs", "--tail", envOr("TAIL", "100"),
	}
	for _, a := range args {
		if a == "--follow" || a == "-f" {
			cmdArgs = append(cmdArgs, "--follow")
		}
	}
	env := []string{"DOCKER_PB_DATA_PATH=" + dataPath, "DOCKER_BUILDER_CACHE_PATH=" + cachePath}
	return runCmd(repoRoot, env, "docker", cmdArgs...)
}

func cmdClean(repoRoot string) error {
	for _, rel := range []string{
		"dist",
		filepath.Join("node_modules", ".vite"),
		filepath.Join("node_modules", ".cache"),
		filepath.Join("backend", "ebook-pocketbase"),
	} {
		_ = os.RemoveAll(filepath.Join(repoRoot, rel))
	}
	fmt.Println("clean: removed build outputs and tool caches")
	return nil
}
