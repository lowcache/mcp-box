package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

var supportedServers = []string{"sqlite", "shell", "filesystem", "fetch"}

// version is stamped at build time with -ldflags "-X main.version=<v>". The
// packaging is the single source of truth for it, so a released binary cannot
// disagree with the derivation that produced it. "dev" is what a plain
// `go build` in a checkout reports.
var version = "dev"

const (
	defaultPidsLimit = "256"
	defaultMemory    = "1g"
	defaultCPUs      = "2"
)

func usage() {
	fmt.Printf(`mcp-box: Turnkey immutable and isolated Linux sandboxes for MCP servers.

Usage:
  %s <command> [arguments]

Commands:
  build <server>                  Build the Nix OCI image and load it into Docker.
  run <server> [options] -- [arg] Run the sandboxed MCP server with strict isolation.
  pull <server>                   Force-pull this CLI version's image from GHCR.
  update <server>                 Rebuild (if Nix is present) or pull this version's image.
  verify <server>                 Verify the published image signature with cosign.
  list                            List pre-configured MCP servers.
  config <server> [options]       Generate a client configuration JSON.
  doctor                          Check Docker, Nix, cosign, and local images.
  ps [--all]                      List running mcp-box containers.
  inspect <container>             Inspect a running mcp-box container.
  logs <container> [--tail N]     Show logs from a running mcp-box container.
  prune [--force]                 Remove local images for other mcp-box versions.
  version                         Print the mcp-box version.
  help                            Show this help menu.

Run Options:
  -w, --workspace <path>          Host directory to mount at /workspace (Default: none)
  -n, --network <none|bridge>     Network access mode (Default: none, except fetch defaults to bridge)
  -e, --env KEY=VALUE             Pass custom environment variable (Can be used multiple times)
      --env-file <path>           Read KEY=VALUE environment variables from a file
      --entrypoint <cmd>          Override the server command (debugging; args after -- go to <cmd>)
      --pids-limit <n>            Max processes/threads in the sandbox (Default: 256)
      --memory <size>             Container memory limit, e.g. 512m or 2g (Default: 1g)
      --cpus <n>                  CPU limit, e.g. 1.5 (Default: 2)

Config Options:
      --workspace <path>          Workspace path inserted into the generated config
      --client <claude|cursor|vscode>  Client config format (Default: claude)

Example:
  %s run sqlite --workspace /tmp/test-db -- --db /workspace/test.db
`, filepath.Base(os.Args[0]), filepath.Base(os.Args[0]))
}

func isSupportedServer(server string) bool {
	for _, s := range supportedServers {
		if s == server {
			return true
		}
	}
	return false
}

func checkDocker() error {
	cmd := exec.Command("docker", "info")
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("Docker daemon is not running or accessible")
	}
	return nil
}

// imageTag returns the immutable tag for this CLI version: released binaries
// pull the image published for their own version, while dev builds track
// latest.
func imageTag() string {
	if version == "" || version == "dev" {
		return "latest"
	}
	return strings.TrimPrefix(version, "v")
}

func localImageName(server string) string {
	return fmt.Sprintf("mcp-box-%s:%s", server, imageTag())
}

func registryImageName(server string) string {
	return fmt.Sprintf("ghcr.io/lowcache/mcp-box-%s:%s", server, imageTag())
}

func flakeImageRef(server string) string {
	if imageTag() == "latest" {
		return ".#" + server
	}
	return fmt.Sprintf("github:lowcache/mcp-box/v%s#%s", imageTag(), server)
}

func imageExists(name string) bool {
	return exec.Command("docker", "image", "inspect", name).Run() == nil
}

func cmdBuild(server string) error {
	if !isSupportedServer(server) {
		return fmt.Errorf("unknown MCP server: '%s'. Available: %s", server, strings.Join(supportedServers, ", "))
	}
	if err := checkDocker(); err != nil {
		return err
	}

	buildRef := flakeImageRef(server)
	fmt.Fprintf(os.Stderr, "Building OCI image for '%s' via Nix (%s) and loading into Docker...\n", server, buildRef)

	// Nix build step to evaluate the stream script.
	buildCmd := exec.Command("nix", "build", buildRef, "--no-link", "--print-out-paths", "--extra-experimental-features", "nix-command flakes")
	if !strings.HasPrefix(buildRef, "github:") {
		executablePath, err := os.Executable()
		if err != nil {
			return fmt.Errorf("failed to get CLI path: %w", err)
		}
		buildCmd.Dir = filepath.Dir(executablePath)
	}
	var buildStderr bytes.Buffer
	buildCmd.Stderr = io.MultiWriter(os.Stderr, &buildStderr)
	out, err := buildCmd.Output()
	if err != nil {
		if detail := strings.TrimSpace(buildStderr.String()); detail != "" {
			return fmt.Errorf("nix build failed: %w: %s", err, detail)
		}
		return fmt.Errorf("nix build failed: %w", err)
	}

	scriptPath := strings.TrimSpace(string(out))

	// Execute stream script and pipe to docker load. Build output stays on
	// stderr so it never corrupts the MCP JSON-RPC stream on stdout.
	runScriptCmd := exec.Command(scriptPath)
	dockerLoadCmd := exec.Command("docker", "load")
	runScriptCmd.Stderr = os.Stderr

	pipe, err := runScriptCmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("failed to open stdout pipe: %w", err)
	}
	dockerLoadCmd.Stdin = pipe
	dockerLoadCmd.Stdout = os.Stderr
	dockerLoadCmd.Stderr = os.Stderr

	if err := runScriptCmd.Start(); err != nil {
		return fmt.Errorf("failed to start stream script: %w", err)
	}
	if err := dockerLoadCmd.Start(); err != nil {
		_ = runScriptCmd.Process.Kill()
		_ = runScriptCmd.Wait()
		return fmt.Errorf("failed to start docker load: %w", err)
	}

	scriptErr := runScriptCmd.Wait()
	loadErr := dockerLoadCmd.Wait()
	if scriptErr != nil {
		return fmt.Errorf("stream script failed: %w", scriptErr)
	}
	if loadErr != nil {
		return fmt.Errorf("docker load failed: %w", loadErr)
	}

	loadedName := fmt.Sprintf("mcp-box-%s:latest", server)
	targetName := localImageName(server)
	if targetName != loadedName {
		tagCmd := exec.Command("docker", "tag", loadedName, targetName)
		tagCmd.Stdout = os.Stderr
		tagCmd.Stderr = os.Stderr
		if err := tagCmd.Run(); err != nil {
			return fmt.Errorf("failed to tag %s as %s: %w", loadedName, targetName, err)
		}
	}

	fmt.Fprintf(os.Stderr, "Successfully loaded %s into Docker.\n", targetName)
	return nil
}

func pullImage(server string) error {
	remote := registryImageName(server)
	local := localImageName(server)

	fmt.Fprintf(os.Stderr, "Pulling %s...\n", remote)
	pullCmd := exec.Command("docker", "pull", remote)
	pullCmd.Stdout = os.Stderr
	pullCmd.Stderr = os.Stderr
	if err := pullCmd.Run(); err != nil {
		return fmt.Errorf("failed to pull image %s: %w", remote, err)
	}

	if local != remote {
		tagCmd := exec.Command("docker", "tag", remote, local)
		tagCmd.Stdout = os.Stderr
		tagCmd.Stderr = os.Stderr
		if err := tagCmd.Run(); err != nil {
			return fmt.Errorf("failed to tag %s as %s: %w", remote, local, err)
		}
	}
	return nil
}

// refreshImage rebuilds with Nix when available and falls back to the registry
// when the local build fails, so a broken local Nix checkout does not strand
// the user.
func refreshImage(server string) error {
	if _, err := exec.LookPath("nix"); err == nil {
		if err := cmdBuild(server); err == nil {
			return nil
		} else {
			fmt.Fprintf(os.Stderr, "Warning: Nix build failed: %v\n", err)
			fmt.Fprintf(os.Stderr, "Falling back to registry pull...\n")
		}
	}
	return pullImage(server)
}

func ensureImage(server string) error {
	name := localImageName(server)
	if imageExists(name) {
		return nil
	}
	fmt.Fprintf(os.Stderr, "Image '%s' not found.\n", name)
	if _, err := exec.LookPath("nix"); err == nil {
		fmt.Fprintf(os.Stderr, "Nix detected: building locally...\n")
	} else {
		fmt.Fprintf(os.Stderr, "Nix not detected: pulling from GHCR...\n")
	}
	return refreshImage(server)
}

// runConfig holds the parsed result of the `run` subcommand's options.
type runConfig struct {
	workspace  string
	network    string
	envs       []string
	envFiles   []string
	entrypoint string
	pidsLimit  string
	memory     string
	cpus       string
	serverArgs []string
}

// defaultNetwork returns the default network mode for a given server.
// Every server is network-isolated by default except `fetch`, whose entire
// purpose is web access.
func defaultNetwork(server string) string {
	if server == "fetch" {
		return "bridge"
	}
	return "none"
}

func isValidNetwork(network string) bool {
	return network == "none" || network == "bridge"
}

func isValidEnv(env string) bool {
	key, _, ok := strings.Cut(env, "=")
	return ok && key != ""
}

func isValidMemory(s string) bool {
	if s == "" {
		return false
	}
	digits := s
	switch strings.ToLower(s[len(s)-1:]) {
	case "b", "k", "m", "g":
		digits = s[:len(s)-1]
	}
	if digits == "" {
		return false
	}
	for _, r := range digits {
		if r < '0' || r > '9' {
			return false
		}
	}
	n, err := strconv.ParseUint(digits, 10, 64)
	return err == nil && n > 0
}

func isValidPidsLimit(s string) bool {
	n, err := strconv.Atoi(s)
	return err == nil && n > 0
}

func isValidCPUs(s string) bool {
	f, err := strconv.ParseFloat(s, 64)
	return err == nil && f > 0
}

// parseRunArgs parses the option list passed after `run <server>`. It is kept
// free of side effects (no filesystem/docker access) so it can be unit tested.
// The workspace path is returned verbatim; absolute-path resolution and
// directory creation happen at execution time in cmdRun.
func parseRunArgs(server string, runArgs []string) (runConfig, error) {
	cfg := runConfig{
		network:   defaultNetwork(server),
		pidsLimit: defaultPidsLimit,
		memory:    defaultMemory,
		cpus:      defaultCPUs,
	}

	for i := 0; i < len(runArgs); i++ {
		arg := runArgs[i]
		switch arg {
		case "-w", "--workspace":
			if i+1 >= len(runArgs) {
				return runConfig{}, fmt.Errorf("error: workspace requires an argument")
			}
			cfg.workspace = runArgs[i+1]
			i++
		case "-n", "--network":
			if i+1 >= len(runArgs) {
				return runConfig{}, fmt.Errorf("error: network requires an argument")
			}
			cfg.network = runArgs[i+1]
			if !isValidNetwork(cfg.network) {
				return runConfig{}, fmt.Errorf("error: network must be one of: none, bridge (got %q)", cfg.network)
			}
			i++
		case "-e", "--env":
			if i+1 >= len(runArgs) {
				return runConfig{}, fmt.Errorf("error: env requires an argument")
			}
			if !isValidEnv(runArgs[i+1]) {
				return runConfig{}, fmt.Errorf("error: env must be KEY=VALUE (got %q)", runArgs[i+1])
			}
			cfg.envs = append(cfg.envs, runArgs[i+1])
			i++
		case "--env-file":
			if i+1 >= len(runArgs) {
				return runConfig{}, fmt.Errorf("error: env-file requires an argument")
			}
			if strings.TrimSpace(runArgs[i+1]) == "" {
				return runConfig{}, fmt.Errorf("error: env-file path must not be empty")
			}
			cfg.envFiles = append(cfg.envFiles, runArgs[i+1])
			i++
		case "--entrypoint":
			if i+1 >= len(runArgs) {
				return runConfig{}, fmt.Errorf("error: entrypoint requires an argument")
			}
			if runArgs[i+1] == "" {
				return runConfig{}, fmt.Errorf("error: entrypoint must not be empty")
			}
			cfg.entrypoint = runArgs[i+1]
			i++
		case "--pids-limit":
			if i+1 >= len(runArgs) {
				return runConfig{}, fmt.Errorf("error: pids-limit requires an argument")
			}
			cfg.pidsLimit = runArgs[i+1]
			if !isValidPidsLimit(cfg.pidsLimit) {
				return runConfig{}, fmt.Errorf("error: pids-limit must be a positive integer (got %q)", cfg.pidsLimit)
			}
			i++
		case "--memory":
			if i+1 >= len(runArgs) {
				return runConfig{}, fmt.Errorf("error: memory requires an argument")
			}
			cfg.memory = runArgs[i+1]
			if !isValidMemory(cfg.memory) {
				return runConfig{}, fmt.Errorf("error: memory must be a positive size like 512m or 2g (got %q)", cfg.memory)
			}
			i++
		case "--cpus":
			if i+1 >= len(runArgs) {
				return runConfig{}, fmt.Errorf("error: cpus requires an argument")
			}
			cfg.cpus = runArgs[i+1]
			if !isValidCPUs(cfg.cpus) {
				return runConfig{}, fmt.Errorf("error: cpus must be a positive number (got %q)", cfg.cpus)
			}
			i++
		case "--":
			cfg.serverArgs = runArgs[i+1:]
			return cfg, nil
		default:
			return runConfig{}, fmt.Errorf("error: unknown run option: %s", arg)
		}
	}

	return cfg, nil
}

// readEnvFile parses a dotenv-style file (KEY=VALUE lines, blank lines and
// # comments ignored) into validated KEY=VALUE entries.
func readEnvFile(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read env file %s: %w", path, err)
	}
	var envs []string
	for i, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !isValidEnv(line) {
			return nil, fmt.Errorf("env file %s line %d: expected KEY=VALUE", path, i+1)
		}
		envs = append(envs, line)
	}
	return envs, nil
}

func dockerRunArgs(server string, cfg runConfig, imageName, workspaceMount string) []string {
	args := []string{
		"run", "--rm", "-i",
		"--init",
		"--pull=never",
		"--read-only",
		"--tmpfs", "/tmp:rw,noexec,nosuid,nodev,size=64m",
		"--tmpfs", "/run:rw,noexec,nosuid,nodev,size=16m",
		"--cap-drop=ALL",
		"--security-opt", "no-new-privileges:true",
		"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
		"--network", cfg.network,
		"--pids-limit", cfg.pidsLimit,
		"--memory", cfg.memory,
		"--cpus", cfg.cpus,
		"--label", "mcp-box.managed=true",
		"--label", "mcp-box.server=" + server,
		"--label", "mcp-box.version=" + version,
	}

	if workspaceMount != "" {
		args = append(args, "--mount", workspaceMount)
	}

	for _, env := range cfg.envs {
		args = append(args, "-e", env)
	}

	if cfg.entrypoint != "" {
		args = append(args, "--entrypoint", cfg.entrypoint)
	}

	args = append(args, imageName)
	args = append(args, cfg.serverArgs...)
	return args
}

func cmdRun(server string, runArgs []string) error {
	if !isSupportedServer(server) {
		return fmt.Errorf("unknown MCP server: '%s'", server)
	}

	// Parse before touching Docker or the registry so a bad flag never triggers
	// an image pull or a Nix build.
	cfg, err := parseRunArgs(server, runArgs)
	if err != nil {
		return err
	}
	for _, path := range cfg.envFiles {
		envs, err := readEnvFile(path)
		if err != nil {
			return err
		}
		cfg.envs = append(cfg.envs, envs...)
	}

	if err := checkDocker(); err != nil {
		return err
	}

	if err := ensureImage(server); err != nil {
		return err
	}

	workspaceMount := ""
	if cfg.workspace != "" {
		absPath, err := filepath.Abs(cfg.workspace)
		if err != nil {
			return fmt.Errorf("failed to resolve workspace path: %w", err)
		}
		if strings.Contains(absPath, ",") {
			return fmt.Errorf("workspace path must not contain commas: %s", absPath)
		}
		if err := os.MkdirAll(absPath, 0755); err != nil {
			return fmt.Errorf("failed to create workspace directory: %w", err)
		}
		workspaceMount = fmt.Sprintf("type=bind,source=%s,target=/workspace", absPath)
	}

	dockerArgs := dockerRunArgs(server, cfg, localImageName(server), workspaceMount)

	// Execute Docker sandbox and directly forward all standard input/output streams
	cmd := exec.Command("docker", dockerArgs...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	return cmd.Run()
}

func cmdPull(server string) error {
	if !isSupportedServer(server) {
		return fmt.Errorf("unknown MCP server: '%s'. Available: %s", server, strings.Join(supportedServers, ", "))
	}
	if err := checkDocker(); err != nil {
		return err
	}
	return pullImage(server)
}

func cmdUpdate(server string) error {
	if !isSupportedServer(server) {
		return fmt.Errorf("unknown MCP server: '%s'. Available: %s", server, strings.Join(supportedServers, ", "))
	}
	if err := checkDocker(); err != nil {
		return err
	}
	return refreshImage(server)
}

func cmdList() {
	fmt.Println("Available sandboxed MCP servers:")
	fmt.Println("  - sqlite      (Python FastMCP, SQLite DB tool execution)")
	fmt.Println("  - shell       (Python FastMCP, sandboxed secure terminal command environment)")
	fmt.Println("  - filesystem  (NodeJS Official, scoped file/directory management)")
	fmt.Println("  - fetch       (Python Official + SSRF guard, isolated safe web fetcher)")
}

func cmdDoctor() error {
	fmt.Println("mcp-box doctor")
	dockerOK := checkDocker() == nil
	if dockerOK {
		versionOut, err := exec.Command("docker", "version", "--format", "{{.Server.Version}}").Output()
		if err == nil && strings.TrimSpace(string(versionOut)) != "" {
			fmt.Printf("  docker: ok (%s)\n", strings.TrimSpace(string(versionOut)))
		} else {
			fmt.Println("  docker: ok")
		}
	} else {
		fmt.Println("  docker: unavailable")
	}
	if _, err := exec.LookPath("nix"); err == nil {
		fmt.Println("  nix: present (local image builds enabled)")
	} else {
		fmt.Println("  nix: not found (GHCR pull fallback)")
	}
	if _, err := exec.LookPath("cosign"); err == nil {
		fmt.Println("  cosign: present (image verification available)")
	} else {
		fmt.Println("  cosign: not found (optional; needed for 'mcp-box verify')")
	}
	for _, s := range supportedServers {
		name := localImageName(s)
		if dockerOK && imageExists(name) {
			fmt.Printf("  image %s: present (%s)\n", s, name)
		} else {
			fmt.Printf("  image %s: missing (%s)\n", s, name)
		}
	}
	fmt.Printf("  cli: mcp-box %s\n", version)
	if !dockerOK {
		return fmt.Errorf("Docker daemon is not accessible")
	}
	return nil
}

func cmdPs(all bool) error {
	if err := checkDocker(); err != nil {
		return err
	}
	args := []string{"ps"}
	if all {
		args = append(args, "-a")
	}
	args = append(args,
		"--filter", "label=mcp-box.managed=true",
		"--format", `table {{.ID}}\t{{.Label "mcp-box.server"}}\t{{.Image}}\t{{.Status}}\t{{.Names}}`,
	)
	cmd := exec.Command("docker", args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func isValidContainerRef(ref string) bool {
	if ref == "" || strings.HasPrefix(ref, "-") {
		return false
	}
	for _, r := range ref {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '.' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func cmdInspect(container string) error {
	if !isValidContainerRef(container) {
		return fmt.Errorf("invalid container id/name: %q", container)
	}
	if err := checkDocker(); err != nil {
		return err
	}
	cmd := exec.Command("docker", "inspect", "--type", "container", container)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func cmdLogs(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("logs requires a container id/name")
	}
	container := args[0]
	if !isValidContainerRef(container) {
		return fmt.Errorf("invalid container id/name: %q", container)
	}
	dockerArgs := []string{"logs"}
	for i := 1; i < len(args); i++ {
		if args[i] == "--tail" && i+1 < len(args) && isValidPidsLimit(args[i+1]) {
			dockerArgs = append(dockerArgs, "--tail", args[i+1])
			i++
			continue
		}
		return fmt.Errorf("logs: unknown or invalid argument %q", args[i])
	}
	dockerArgs = append(dockerArgs, container)
	if err := checkDocker(); err != nil {
		return err
	}
	cmd := exec.Command("docker", dockerArgs...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func staleLocalImages(images []string, currentTag string) []string {
	var stale []string
	for _, ref := range images {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			continue
		}
		managed := strings.HasPrefix(ref, "mcp-box-") || strings.HasPrefix(ref, "ghcr.io/lowcache/mcp-box-")
		if !managed {
			continue
		}
		idx := strings.LastIndex(ref, ":")
		if idx <= 0 {
			continue
		}
		tag := ref[idx+1:]
		if tag == "" || tag == "<none>" || tag == currentTag {
			continue
		}
		stale = append(stale, ref)
	}
	sort.Strings(stale)
	return stale
}

func cmdPrune(force bool) error {
	if err := checkDocker(); err != nil {
		return err
	}
	out, err := exec.Command("docker", "images", "--format", "{{.Repository}}:{{.Tag}}").Output()
	if err != nil {
		return fmt.Errorf("failed to list local images: %w", err)
	}
	stale := staleLocalImages(strings.Split(string(out), "\n"), imageTag())
	if len(stale) == 0 {
		fmt.Println("No stale local mcp-box images.")
		return nil
	}
	if !force {
		fmt.Println("Would remove these stale local images:")
		for _, ref := range stale {
			fmt.Println("  " + ref)
		}
		fmt.Println("Run 'mcp-box prune --force' to remove them.")
		return nil
	}
	for _, ref := range stale {
		fmt.Println("Removing " + ref)
		cmd := exec.Command("docker", "rmi", ref)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("failed to remove %s: %w", ref, err)
		}
	}
	return nil
}

func cosignVerifyArgs(server string) []string {
	identity := `^https://github\.com/lowcache/mcp-box/\.github/workflows/publish-images\.yml@refs/tags/v.*$`
	return []string{
		"verify",
		"--certificate-identity-regexp", identity,
		"--certificate-oidc-issuer", "https://token.actions.githubusercontent.com",
		registryImageName(server),
	}
}

func cmdVerify(server string) error {
	if !isSupportedServer(server) {
		return fmt.Errorf("unknown MCP server: '%s'. Available: %s", server, strings.Join(supportedServers, ", "))
	}
	if _, err := exec.LookPath("cosign"); err != nil {
		return fmt.Errorf("cosign not found in PATH; install cosign to verify image signatures")
	}
	cmd := exec.Command("cosign", cosignVerifyArgs(server)...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("image signature verification failed for %s: %w", registryImageName(server), err)
	}
	fmt.Printf("Verified image signature: %s\n", registryImageName(server))
	return nil
}

type mcpServerConfig struct {
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

type clientConfig struct {
	McpServers map[string]mcpServerConfig `json:"mcpServers"`
}

type vscodeServerConfig struct {
	Type    string   `json:"type"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

type vscodeConfig struct {
	Servers map[string]vscodeServerConfig `json:"servers"`
}

const placeholderWorkspace = "/absolute/path/to/your/workspace"

type configOptions struct {
	workspace string
	client    string
}

func parseConfigArgs(args []string) (configOptions, error) {
	opts := configOptions{workspace: placeholderWorkspace, client: "claude"}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--workspace":
			if i+1 >= len(args) {
				return configOptions{}, fmt.Errorf("config: --workspace requires an argument")
			}
			if strings.TrimSpace(args[i+1]) == "" {
				return configOptions{}, fmt.Errorf("config: workspace path must not be empty")
			}
			opts.workspace = args[i+1]
			i++
		case "--client":
			if i+1 >= len(args) {
				return configOptions{}, fmt.Errorf("config: --client requires an argument")
			}
			opts.client = args[i+1]
			switch opts.client {
			case "claude", "cursor", "vscode":
			default:
				return configOptions{}, fmt.Errorf("config: client must be one of: claude, cursor, vscode (got %q)", opts.client)
			}
			i++
		default:
			return configOptions{}, fmt.Errorf("config: unknown option %q", args[i])
		}
	}
	return opts, nil
}

func buildServerArgs(server, workspace string) ([]string, error) {
	if !isSupportedServer(server) {
		return nil, fmt.Errorf("unknown MCP server: '%s'", server)
	}
	args := []string{"run", server, "--workspace", workspace}
	if server == "sqlite" {
		args = append(args, "--", "--db", "/workspace/db.sqlite")
	} else if server == "filesystem" {
		args = append(args, "--", "/workspace")
	}
	return args, nil
}

func buildClientConfig(server, executablePath string, opts configOptions) (any, error) {
	args, err := buildServerArgs(server, opts.workspace)
	if err != nil {
		return nil, err
	}
	if opts.client == "" {
		opts.client = "claude"
	}
	name := "mcp-box-" + server
	switch opts.client {
	case "claude", "cursor":
		return clientConfig{
			McpServers: map[string]mcpServerConfig{
				name: {Command: executablePath, Args: args},
			},
		}, nil
	case "vscode":
		return vscodeConfig{
			Servers: map[string]vscodeServerConfig{
				name: {Type: "stdio", Command: executablePath, Args: args},
			},
		}, nil
	default:
		return nil, fmt.Errorf("config: client must be one of: claude, cursor, vscode (got %q)", opts.client)
	}
}

func cmdConfig(server string, args []string) error {
	opts, err := parseConfigArgs(args)
	if err != nil {
		return err
	}
	if opts.workspace != placeholderWorkspace && !filepath.IsAbs(opts.workspace) {
		abs, err := filepath.Abs(opts.workspace)
		if err != nil {
			return fmt.Errorf("failed to resolve workspace path: %w", err)
		}
		opts.workspace = abs
	}

	executablePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("failed to get absolute executable path: %w", err)
	}

	cfg, err := buildClientConfig(server, executablePath, opts)
	if err != nil {
		return err
	}

	out, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal JSON: %w", err)
	}

	target := "'claude_desktop_config.json' or '.mcp.json'"
	if opts.client == "cursor" {
		target = "'.cursor/mcp.json'"
	} else if opts.client == "vscode" {
		target = "'.vscode/mcp.json'"
	}
	fmt.Printf("Add the following snippet to %s:\n\n%s\n", target, out)
	return nil
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(1)
	}

	command := os.Args[1]

	switch command {
	case "build":
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "Error: Please specify which MCP server to build.")
			os.Exit(1)
		}
		if err := cmdBuild(os.Args[2]); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	case "run":
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "Error: Please specify which MCP server to run.")
			os.Exit(1)
		}
		if err := cmdRun(os.Args[2], os.Args[3:]); err != nil {
			// Forward correct exit code from docker process if possible
			if exitErr, ok := err.(*exec.ExitError); ok {
				os.Exit(exitErr.ExitCode())
			}
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	case "pull":
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "Error: Please specify which MCP server to pull.")
			os.Exit(1)
		}
		if err := cmdPull(os.Args[2]); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	case "update":
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "Error: Please specify which MCP server to update.")
			os.Exit(1)
		}
		if err := cmdUpdate(os.Args[2]); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	case "verify":
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "Error: Please specify which MCP server to verify.")
			os.Exit(1)
		}
		if err := cmdVerify(os.Args[2]); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	case "doctor":
		if err := cmdDoctor(); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	case "ps":
		all := false
		if len(os.Args) > 3 || (len(os.Args) == 3 && os.Args[2] != "--all") {
			fmt.Fprintln(os.Stderr, "Error: usage: mcp-box ps [--all]")
			os.Exit(1)
		}
		if len(os.Args) == 3 {
			all = true
		}
		if err := cmdPs(all); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	case "inspect":
		if len(os.Args) != 3 {
			fmt.Fprintln(os.Stderr, "Error: usage: mcp-box inspect <container>")
			os.Exit(1)
		}
		if err := cmdInspect(os.Args[2]); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	case "logs":
		if err := cmdLogs(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	case "prune":
		force := false
		if len(os.Args) > 3 || (len(os.Args) == 3 && os.Args[2] != "--force") {
			fmt.Fprintln(os.Stderr, "Error: usage: mcp-box prune [--force]")
			os.Exit(1)
		}
		if len(os.Args) == 3 {
			force = true
		}
		if err := cmdPrune(force); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	case "list":
		cmdList()
	case "config":
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "Error: Please specify which MCP server to configure.")
			os.Exit(1)
		}
		if err := cmdConfig(os.Args[2], os.Args[3:]); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	case "version", "-v", "--version":
		fmt.Printf("mcp-box %s\n", version)
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "Error: Unknown command '%s'\n", command)
		usage()
		os.Exit(1)
	}
}
