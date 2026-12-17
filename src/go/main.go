package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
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
  list                            List pre-configured MCP servers.
  config <server>                 Generate a Claude Desktop/Claude Code configuration JSON.
  version                         Print the mcp-box version.
  help                            Show this help menu.

Run Options:
  -w, --workspace <path>          Host directory to mount at /workspace (Default: none)
  -n, --network <none|bridge>     Network access mode (Default: none, except fetch defaults to bridge)
  -e, --env KEY=VALUE             Pass custom environment variable (Can be used multiple times)
      --entrypoint <cmd>          Override the server command (debugging; args after -- go to <cmd>)
      --pids-limit <n>            Max processes/threads in the sandbox (Default: 256)
      --memory <size>             Container memory limit, e.g. 512m or 2g (Default: 1g)
      --cpus <n>                  CPU limit, e.g. 1.5 (Default: 2)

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

func dockerRunArgs(cfg runConfig, imageName, workspaceMount string) []string {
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

	dockerArgs := dockerRunArgs(cfg, localImageName(server), workspaceMount)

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
	fmt.Println("  - fetch       (NodeJS Official, isolated safe web crawler/fetcher)")
}

type mcpServerConfig struct {
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

type clientConfig struct {
	McpServers map[string]mcpServerConfig `json:"mcpServers"`
}

func buildClientConfig(server, executablePath string) (clientConfig, error) {
	if !isSupportedServer(server) {
		return clientConfig{}, fmt.Errorf("unknown MCP server: '%s'", server)
	}

	workspaceSuggestion := "/absolute/path/to/your/workspace"
	args := []string{"run", server, "--workspace", workspaceSuggestion}

	// Extra suggestions based on server types
	if server == "sqlite" {
		args = append(args, "--", "--db", "/workspace/db.sqlite")
	} else if server == "filesystem" {
		args = append(args, "--", "/workspace")
	}

	return clientConfig{
		McpServers: map[string]mcpServerConfig{
			"mcp-box-" + server: {
				Command: executablePath,
				Args:    args,
			},
		},
	}, nil
}

func cmdConfig(server string) error {
	executablePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("failed to get absolute executable path: %w", err)
	}

	cfg, err := buildClientConfig(server, executablePath)
	if err != nil {
		return err
	}

	out, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal JSON: %w", err)
	}

	fmt.Println("Add the following snippet to your 'claude_desktop_config.json' or equivalent AI client configuration:")
	fmt.Println()
	fmt.Println(string(out))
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
	case "list":
		cmdList()
	case "config":
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "Error: Please specify which MCP server to configure.")
			os.Exit(1)
		}
		if len(os.Args) > 3 {
			fmt.Fprintln(os.Stderr, "Error: config takes no extra arguments.")
			os.Exit(1)
		}
		if err := cmdConfig(os.Args[2]); err != nil {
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
