package main

import (
	"bufio"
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
	"sync"
	"time"
)

var supportedServers = []string{"sqlite", "shell", "filesystem", "git", "fetch"}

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
  config --spec <path> [--client <c>]  Generate multi-server config from a spec file.
  doctor                          Check Docker, Nix, cosign, and local images.
  ps [--all]                      List running mcp-box containers.
  inspect <container>             Inspect a running mcp-box container.
  logs <container> [--tail N]     Show logs from a running mcp-box container.
  audit [--tail N]                Show recent events from the local audit log.
  digest <server>                 Print the local image id and repo digests.
  prune [--force]                 Remove local images for other mcp-box versions.
  version                         Print the mcp-box version.
  help                            Show this help menu.

Run Options:
  -p, --profile <name>            Policy profile: readonly, dev, trusted, internet-off, internet-on
      --policy <path>             JSON policy file (CLI flags override policy fields)
  -w, --workspace <path>          Host directory to mount at /workspace (Default: none)
      --workspace-readonly        Mount the workspace read-only
  -n, --network <none|bridge>     Network access mode (Default: none, except fetch defaults to bridge)
  -e, --env KEY=VALUE             Pass custom environment variable (Can be used multiple times)
      --env-file <path>           Read KEY=VALUE environment variables from a file
      --secret KEY=HOSTPATH       Mount a host file read-only at /run/secrets/KEY; sets KEY_FILE
      --entrypoint <cmd>          Override the server command (debugging; args after -- go to <cmd>)
      --pids-limit <n>            Max processes/threads in the sandbox (Default: 256)
      --memory <size>             Container memory limit, e.g. 512m or 2g (Default: 1g)
      --cpus <n>                  CPU limit, e.g. 1.5 (Default: 2)
      --runtime <name>            Docker runtime (e.g. runsc for gVisor)
      --image-digest <sha256:..>  Require the local image to match this digest
      --audit-log <path|off>      Audit log path (Default: XDG state dir, or off)
      --allow-tools <a,b>         Comma-separated tool allowlist (others are hidden/blocked)
      --deny-tools <a,b>          Comma-separated tool denylist (wins over allowlist)
      --approve-tools <a,b>       Tools that require the approval hook before execution
      --approval-hook <cmd>       Shell command run for approve-tools (exit 0 allows)

Config Options:
      --workspace <path>          Workspace path inserted into the generated config
      --profile <name>            Policy profile to include in the generated run args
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

// containerEngine returns the container CLI to use. MCP_BOX_ENGINE allows
// pointing at a compatible engine such as rootless podman.
func containerEngine() string {
	engine := strings.TrimSpace(os.Getenv("MCP_BOX_ENGINE"))
	if engine == "" {
		return "docker"
	}
	if strings.ContainsAny(engine, "/\\ \t\r\n") || strings.HasPrefix(engine, "-") {
		return "docker"
	}
	for _, r := range engine {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '.' || r == '-' {
			continue
		}
		return "docker"
	}
	return engine
}

func checkDocker() error {
	engine := containerEngine()
	cmd := exec.Command(engine, "info")
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s daemon is not running or accessible", engine)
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
	return exec.Command(containerEngine(), "image", "inspect", name).Run() == nil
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
	dockerLoadCmd := exec.Command(containerEngine(), "load")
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
		tagCmd := exec.Command(containerEngine(), "tag", loadedName, targetName)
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
	pullCmd := exec.Command(containerEngine(), "pull", remote)
	pullCmd.Stdout = os.Stderr
	pullCmd.Stderr = os.Stderr
	if err := pullCmd.Run(); err != nil {
		return fmt.Errorf("failed to pull image %s: %w", remote, err)
	}

	if local != remote {
		tagCmd := exec.Command(containerEngine(), "tag", remote, local)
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

type localImageInfo struct {
	ID          string   `json:"Id"`
	RepoDigests []string `json:"RepoDigests"`
}

func inspectLocalImage(name string) (localImageInfo, error) {
	out, err := exec.Command(containerEngine(), "image", "inspect", name).Output()
	if err != nil {
		return localImageInfo{}, fmt.Errorf("failed to inspect image %s: %w", name, err)
	}
	var images []localImageInfo
	if err := json.Unmarshal(out, &images); err != nil || len(images) == 0 {
		return localImageInfo{}, fmt.Errorf("failed to parse image inspect output for %s", name)
	}
	return images[0], nil
}

func verifyImageDigest(server, expected string) error {
	if expected == "" {
		return nil
	}
	name := localImageName(server)
	info, err := inspectLocalImage(name)
	if err != nil {
		return err
	}
	if info.ID == expected {
		return nil
	}
	for _, digest := range info.RepoDigests {
		if strings.HasSuffix(digest, "@"+expected) {
			return nil
		}
	}
	return fmt.Errorf("image digest mismatch for %s: expected %s, got image id %s (repo digests: %s)",
		name, expected, info.ID, strings.Join(info.RepoDigests, ", "))
}

func cmdDigest(server string) error {
	if !isSupportedServer(server) {
		return fmt.Errorf("unknown MCP server: '%s'. Available: %s", server, strings.Join(supportedServers, ", "))
	}
	if err := checkDocker(); err != nil {
		return err
	}
	info, err := inspectLocalImage(localImageName(server))
	if err != nil {
		return fmt.Errorf("image %s not available locally (run 'mcp-box pull %s' or 'mcp-box build %s'): %w",
			localImageName(server), server, server, err)
	}
	out, err := json.MarshalIndent(map[string]any{
		"server":       server,
		"image":        localImageName(server),
		"id":           info.ID,
		"repo_digests": info.RepoDigests,
	}, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal digest output: %w", err)
	}
	fmt.Println(string(out))
	return nil
}

// runConfig holds the parsed result of the `run` subcommand's options.
type runConfig struct {
	profile           string
	policyPath        string
	workspace         string
	workspaceReadonly bool
	network           string
	envs              []string
	envFiles          []string
	secrets           []string
	entrypoint        string
	pidsLimit         string
	memory            string
	cpus              string
	runtime           string
	imageDigest       string
	auditLog          string
	allowTools        []string
	denyTools         []string
	approveTools      []string
	approvalHook      string
	serverArgs        []string
}

type profilePolicy struct {
	network           string
	workspaceReadonly bool
}

var profilePolicies = map[string]profilePolicy{
	"readonly":     {network: "none", workspaceReadonly: true},
	"dev":          {network: "none"},
	"trusted":      {network: "bridge"},
	"internet-off": {network: "none"},
	"internet-on":  {network: "bridge"},
}

func isValidProfile(profile string) bool {
	_, ok := profilePolicies[profile]
	return ok
}

// policyFile is the on-disk policy shape accepted by --policy.
type policyFile struct {
	Profile           string   `json:"profile"`
	Network           string   `json:"network"`
	Workspace         string   `json:"workspace"`
	WorkspaceReadonly *bool    `json:"workspace_readonly"`
	PidsLimit         string   `json:"pids_limit"`
	Memory            string   `json:"memory"`
	CPUs              string   `json:"cpus"`
	Runtime           string   `json:"runtime"`
	ImageDigest       string   `json:"image_digest"`
	AuditLog          string   `json:"audit_log"`
	Env               []string `json:"env"`
	Secrets           []string `json:"secrets"`
	AllowTools        []string `json:"allow_tools"`
	DenyTools         []string `json:"deny_tools"`
	ApproveTools      []string `json:"approve_tools"`
	ApprovalHook      string   `json:"approval_hook"`
}

func isValidRuntime(name string) bool {
	return strings.TrimSpace(name) != "" && !strings.HasPrefix(name, "-") && !strings.ContainsAny(name, " \t\r\n")
}

func isValidImageDigest(digest string) bool {
	const prefix = "sha256:"
	if !strings.HasPrefix(digest, prefix) || len(digest) != len(prefix)+64 {
		return false
	}
	for _, r := range digest[len(prefix):] {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') {
			continue
		}
		return false
	}
	return true
}

func parseSecretArg(value string) (string, string, error) {
	key, path, ok := strings.Cut(value, "=")
	if !ok || key == "" || path == "" {
		return "", "", fmt.Errorf("secret must be KEY=HOSTPATH (got %q)", value)
	}
	if !isSecretKey(key) {
		return "", "", fmt.Errorf("invalid secret key %q", key)
	}
	if strings.ContainsAny(path, ",\r\n") {
		return "", "", fmt.Errorf("secret path must not contain commas or newlines")
	}
	return key, path, nil
}

func isSecretKey(key string) bool {
	if key == "" {
		return false
	}
	for i, r := range key {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_' || (i > 0 && r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return true
}

func normalizeSecrets(secrets []string, baseDir string) ([]string, error) {
	normalized := make([]string, 0, len(secrets))
	for _, spec := range secrets {
		key, path, err := parseSecretArg(spec)
		if err != nil {
			return nil, err
		}
		if baseDir != "" && !filepath.IsAbs(path) {
			path = filepath.Join(baseDir, path)
		}
		normalized = append(normalized, key+"="+path)
	}
	return normalized, nil
}

func validateToolList(label string, tools []string) error {
	for _, tool := range tools {
		if tool == "" || strings.ContainsAny(tool, " \t\r\n") {
			return fmt.Errorf("%s: invalid tool name %q", label, tool)
		}
	}
	return nil
}

func readPolicyFile(path string) (*policyFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read policy file %s: %w", path, err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var pf policyFile
	if err := dec.Decode(&pf); err != nil {
		return nil, fmt.Errorf("invalid policy file %s: %w", path, err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, fmt.Errorf("invalid policy file %s: trailing data", path)
	}
	if pf.Profile != "" && !isValidProfile(pf.Profile) {
		return nil, fmt.Errorf("invalid policy file %s: unknown profile %q", path, pf.Profile)
	}
	if pf.Network != "" && !isValidNetwork(pf.Network) {
		return nil, fmt.Errorf("invalid policy file %s: network must be none or bridge", path)
	}
	if pf.PidsLimit != "" && !isValidPidsLimit(pf.PidsLimit) {
		return nil, fmt.Errorf("invalid policy file %s: pids_limit must be a positive integer", path)
	}
	if pf.Memory != "" && !isValidMemory(pf.Memory) {
		return nil, fmt.Errorf("invalid policy file %s: invalid memory value %q", path, pf.Memory)
	}
	if pf.CPUs != "" && !isValidCPUs(pf.CPUs) {
		return nil, fmt.Errorf("invalid policy file %s: cpus must be a positive number", path)
	}
	if pf.Runtime != "" && !isValidRuntime(pf.Runtime) {
		return nil, fmt.Errorf("invalid policy file %s: invalid runtime %q", path, pf.Runtime)
	}
	if pf.ImageDigest != "" && !isValidImageDigest(pf.ImageDigest) {
		return nil, fmt.Errorf("invalid policy file %s: invalid image_digest %q", path, pf.ImageDigest)
	}
	for _, env := range pf.Env {
		if !isValidEnv(env) {
			return nil, fmt.Errorf("invalid policy file %s: env entry must be KEY=VALUE (got %q)", path, env)
		}
	}
	normalized, err := normalizeSecrets(pf.Secrets, filepath.Dir(path))
	if err != nil {
		return nil, fmt.Errorf("invalid policy file %s: %w", path, err)
	}
	pf.Secrets = normalized
	if err := validateToolList("policy "+path, append(append([]string{}, pf.AllowTools...), append(pf.DenyTools, pf.ApproveTools...)...)); err != nil {
		return nil, err
	}
	if (len(pf.ApproveTools) > 0) != (pf.ApprovalHook != "") {
		return nil, fmt.Errorf("invalid policy file %s: approve_tools and approval_hook must be set together", path)
	}
	return &pf, nil
}

func parseToolList(value string) ([]string, error) {
	if strings.TrimSpace(value) == "" {
		return nil, fmt.Errorf("tool list must not be empty")
	}
	parts := strings.Split(value, ",")
	tools := make([]string, 0, len(parts))
	for _, part := range parts {
		tool := strings.TrimSpace(part)
		if err := validateToolList("tool list", []string{tool}); err != nil {
			return nil, err
		}
		tools = append(tools, tool)
	}
	return tools, nil
}

func scanSetFlags(args []string) map[string]bool {
	set := map[string]bool{}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--":
			return set
		case "-p", "--profile":
			set["profile"] = true
			i++
		case "-w", "--workspace":
			set["workspace"] = true
			i++
		case "--workspace-readonly":
			set["workspace_ro"] = true
		case "-n", "--network":
			set["network"] = true
			i++
		case "-e", "--env":
			set["env"] = true
			i++
		case "--env-file":
			set["env_file"] = true
			i++
		case "--secret":
			set["secrets"] = true
			i++
		case "--entrypoint":
			set["entrypoint"] = true
			i++
		case "--pids-limit":
			set["pids"] = true
			i++
		case "--memory":
			set["memory"] = true
			i++
		case "--cpus":
			set["cpus"] = true
			i++
		case "--runtime":
			set["runtime"] = true
			i++
		case "--image-digest":
			set["image_digest"] = true
			i++
		case "--audit-log":
			set["audit"] = true
			i++
		case "--policy":
			set["policy"] = true
			i++
		case "--allow-tools":
			set["allow_tools"] = true
			i++
		case "--deny-tools":
			set["deny_tools"] = true
			i++
		case "--approve-tools":
			set["approve_tools"] = true
			i++
		case "--approval-hook":
			set["approval_hook"] = true
			i++
		}
	}
	return set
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

parseLoop:
	for i := 0; i < len(runArgs); i++ {
		arg := runArgs[i]
		switch arg {
		case "-p", "--profile":
			if i+1 >= len(runArgs) {
				return runConfig{}, fmt.Errorf("error: profile requires an argument")
			}
			cfg.profile = runArgs[i+1]
			if !isValidProfile(cfg.profile) {
				return runConfig{}, fmt.Errorf("error: profile must be one of: readonly, dev, trusted, internet-off, internet-on (got %q)", cfg.profile)
			}
			i++
		case "-w", "--workspace":
			if i+1 >= len(runArgs) {
				return runConfig{}, fmt.Errorf("error: workspace requires an argument")
			}
			cfg.workspace = runArgs[i+1]
			i++
		case "--workspace-readonly":
			cfg.workspaceReadonly = true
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
		case "--secret":
			if i+1 >= len(runArgs) {
				return runConfig{}, fmt.Errorf("error: secret requires an argument")
			}
			if _, _, err := parseSecretArg(runArgs[i+1]); err != nil {
				return runConfig{}, fmt.Errorf("error: %v", err)
			}
			cfg.secrets = append(cfg.secrets, runArgs[i+1])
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
		case "--runtime":
			if i+1 >= len(runArgs) {
				return runConfig{}, fmt.Errorf("error: runtime requires an argument")
			}
			if !isValidRuntime(runArgs[i+1]) {
				return runConfig{}, fmt.Errorf("error: runtime must be a non-empty name (got %q)", runArgs[i+1])
			}
			cfg.runtime = runArgs[i+1]
			i++
		case "--image-digest":
			if i+1 >= len(runArgs) {
				return runConfig{}, fmt.Errorf("error: image-digest requires an argument")
			}
			if !isValidImageDigest(runArgs[i+1]) {
				return runConfig{}, fmt.Errorf("error: image-digest must be sha256:<64 lowercase hex> (got %q)", runArgs[i+1])
			}
			cfg.imageDigest = runArgs[i+1]
			i++
		case "--audit-log":
			if i+1 >= len(runArgs) {
				return runConfig{}, fmt.Errorf("error: audit-log requires an argument")
			}
			if strings.TrimSpace(runArgs[i+1]) == "" {
				return runConfig{}, fmt.Errorf("error: audit-log path must not be empty")
			}
			cfg.auditLog = runArgs[i+1]
			i++
		case "--policy":
			if i+1 >= len(runArgs) {
				return runConfig{}, fmt.Errorf("error: policy requires an argument")
			}
			if strings.TrimSpace(runArgs[i+1]) == "" {
				return runConfig{}, fmt.Errorf("error: policy path must not be empty")
			}
			cfg.policyPath = runArgs[i+1]
			i++
		case "--allow-tools":
			if i+1 >= len(runArgs) {
				return runConfig{}, fmt.Errorf("error: allow-tools requires an argument")
			}
			tools, err := parseToolList(runArgs[i+1])
			if err != nil {
				return runConfig{}, fmt.Errorf("error: %v", err)
			}
			cfg.allowTools = append(cfg.allowTools, tools...)
			i++
		case "--deny-tools":
			if i+1 >= len(runArgs) {
				return runConfig{}, fmt.Errorf("error: deny-tools requires an argument")
			}
			tools, err := parseToolList(runArgs[i+1])
			if err != nil {
				return runConfig{}, fmt.Errorf("error: %v", err)
			}
			cfg.denyTools = append(cfg.denyTools, tools...)
			i++
		case "--approve-tools":
			if i+1 >= len(runArgs) {
				return runConfig{}, fmt.Errorf("error: approve-tools requires an argument")
			}
			tools, err := parseToolList(runArgs[i+1])
			if err != nil {
				return runConfig{}, fmt.Errorf("error: %v", err)
			}
			cfg.approveTools = append(cfg.approveTools, tools...)
			i++
		case "--approval-hook":
			if i+1 >= len(runArgs) {
				return runConfig{}, fmt.Errorf("error: approval-hook requires an argument")
			}
			if strings.TrimSpace(runArgs[i+1]) == "" {
				return runConfig{}, fmt.Errorf("error: approval-hook must not be empty")
			}
			cfg.approvalHook = runArgs[i+1]
			i++
		case "--":
			cfg.serverArgs = runArgs[i+1:]
			break parseLoop
		default:
			return runConfig{}, fmt.Errorf("error: unknown run option: %s", arg)
		}
	}

	setFlags := scanSetFlags(runArgs)
	var pf *policyFile
	if cfg.policyPath != "" {
		loaded, err := readPolicyFile(cfg.policyPath)
		if err != nil {
			return runConfig{}, err
		}
		pf = loaded
	}

	effectiveProfile := cfg.profile
	if effectiveProfile == "" && pf != nil && pf.Profile != "" {
		effectiveProfile = pf.Profile
	}
	if effectiveProfile != "" && !isValidProfile(effectiveProfile) {
		return runConfig{}, fmt.Errorf("error: unknown profile %q", effectiveProfile)
	}
	profile := profilePolicy{}
	if effectiveProfile != "" {
		profile = profilePolicies[effectiveProfile]
	}
	cfg.profile = effectiveProfile

	if !setFlags["network"] {
		if profile.network != "" {
			cfg.network = profile.network
		}
		if pf != nil && pf.Network != "" {
			cfg.network = pf.Network
		}
	}
	if !setFlags["workspace_ro"] {
		if pf != nil && pf.WorkspaceReadonly != nil {
			cfg.workspaceReadonly = *pf.WorkspaceReadonly
		} else {
			cfg.workspaceReadonly = profile.workspaceReadonly
		}
	}
	if !setFlags["workspace"] && pf != nil && pf.Workspace != "" {
		workspace := pf.Workspace
		if !filepath.IsAbs(workspace) {
			workspace = filepath.Join(filepath.Dir(cfg.policyPath), workspace)
		}
		cfg.workspace = workspace
	}
	if !setFlags["pids"] && pf != nil && pf.PidsLimit != "" {
		cfg.pidsLimit = pf.PidsLimit
	}
	if !setFlags["memory"] && pf != nil && pf.Memory != "" {
		cfg.memory = pf.Memory
	}
	if !setFlags["cpus"] && pf != nil && pf.CPUs != "" {
		cfg.cpus = pf.CPUs
	}
	if !setFlags["runtime"] && pf != nil && pf.Runtime != "" {
		cfg.runtime = pf.Runtime
	}
	if !setFlags["image_digest"] && pf != nil && pf.ImageDigest != "" {
		cfg.imageDigest = pf.ImageDigest
	}
	if !setFlags["audit"] && pf != nil && pf.AuditLog != "" {
		cfg.auditLog = pf.AuditLog
	}
	if !setFlags["allow_tools"] && pf != nil && len(pf.AllowTools) > 0 {
		cfg.allowTools = append([]string{}, pf.AllowTools...)
	}
	if !setFlags["deny_tools"] && pf != nil && len(pf.DenyTools) > 0 {
		cfg.denyTools = append([]string{}, pf.DenyTools...)
	}
	if !setFlags["approve_tools"] && pf != nil && len(pf.ApproveTools) > 0 {
		cfg.approveTools = append([]string{}, pf.ApproveTools...)
	}
	if !setFlags["approval_hook"] && pf != nil && pf.ApprovalHook != "" {
		cfg.approvalHook = pf.ApprovalHook
	}
	if pf != nil && len(pf.Env) > 0 {
		cfg.envs = append(append([]string{}, pf.Env...), cfg.envs...)
	}
	if pf != nil && len(pf.Secrets) > 0 {
		if len(cfg.secrets) == 0 {
			cfg.secrets = append([]string{}, pf.Secrets...)
		} else {
			cliKeys := map[string]bool{}
			for _, spec := range cfg.secrets {
				key, _, _ := strings.Cut(spec, "=")
				cliKeys[key] = true
			}
			merged := make([]string, 0, len(pf.Secrets)+len(cfg.secrets))
			for _, spec := range pf.Secrets {
				key, _, _ := strings.Cut(spec, "=")
				if !cliKeys[key] {
					merged = append(merged, spec)
				}
			}
			cfg.secrets = append(merged, cfg.secrets...)
		}
	}
	if (len(cfg.approveTools) > 0) != (cfg.approvalHook != "") {
		return runConfig{}, fmt.Errorf("error: approve-tools and approval-hook must be set together")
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

func dockerRunArgs(server string, cfg runConfig, imageName, workspaceMount string, extraMounts ...string) []string {
	args := []string{
		"run", "--rm", "-i",
		"--init",
		"--pull=never",
		"--read-only",
		"--tmpfs", "/tmp:rw,noexec,nosuid,nodev,size=64m",
		"--tmpfs", "/run:rw,noexec,nosuid,nodev,size=16m",
		"--cap-drop=ALL",
		"--security-opt", "no-new-privileges:true",
	}
	args = append(args, userArgs()...)
	args = append(args,
		"--network", cfg.network,
		"--pids-limit", cfg.pidsLimit,
		"--memory", cfg.memory,
		"--cpus", cfg.cpus,
		"--label", "mcp-box.managed=true",
		"--label", "mcp-box.server="+server,
		"--label", "mcp-box.version="+version,
	)

	if cfg.runtime != "" {
		args = append(args, "--runtime", cfg.runtime)
	}

	if workspaceMount != "" {
		args = append(args, "--mount", workspaceMount)
	}
	for _, mount := range extraMounts {
		args = append(args, "--mount", mount)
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

type toolPolicy struct {
	server  string
	allow   map[string]bool
	deny    map[string]bool
	approve map[string]bool
	hook    string
}

func newToolPolicy(server string, cfg runConfig) *toolPolicy {
	if len(cfg.allowTools) == 0 && len(cfg.denyTools) == 0 && len(cfg.approveTools) == 0 && cfg.approvalHook == "" {
		return nil
	}
	p := &toolPolicy{
		server:  server,
		allow:   map[string]bool{},
		deny:    map[string]bool{},
		approve: map[string]bool{},
		hook:    cfg.approvalHook,
	}
	for _, t := range cfg.allowTools {
		p.allow[t] = true
	}
	for _, t := range cfg.denyTools {
		p.deny[t] = true
	}
	for _, t := range cfg.approveTools {
		p.approve[t] = true
	}
	return p
}

func (p *toolPolicy) allowed(name string) bool {
	if p == nil {
		return true
	}
	if p.deny[name] {
		return false
	}
	if len(p.allow) > 0 && !p.allow[name] {
		return false
	}
	return true
}

func (p *toolPolicy) needsApproval(name string) bool {
	return p != nil && p.hook != "" && p.approve[name]
}

func (p *toolPolicy) approveCall(tool string, args json.RawMessage) error {
	if !p.needsApproval(tool) {
		return nil
	}
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	payload, err := json.Marshal(map[string]any{
		"server":    p.server,
		"tool":      tool,
		"arguments": args,
	})
	if err != nil {
		return err
	}
	hook := exec.Command("sh", "-c", p.hook)
	hook.Stdin = bytes.NewReader(append(payload, '\n'))
	hook.Stdout = os.Stderr
	hook.Stderr = os.Stderr
	hook.Env = append(os.Environ(), "MCP_BOX_SERVER="+p.server, "MCP_BOX_TOOL="+tool)
	if err := hook.Run(); err != nil {
		return fmt.Errorf("approval hook rejected tool %q: %w", tool, err)
	}
	return nil
}

func jsonRPCErrorLine(id json.RawMessage, message string) []byte {
	payload := map[string]any{
		"jsonrpc": "2.0",
		"id":      json.RawMessage(id),
		"error": map[string]any{
			"code":    -32603,
			"message": message,
		},
	}
	data, _ := json.Marshal(payload)
	return append(data, '\n')
}

func (p *toolPolicy) processClientMessage(line []byte, writeOut func([]byte) error) (bool, error) {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return true, nil
	}
	var req map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &req); err != nil {
		return true, nil
	}
	var method string
	if raw, ok := req["method"]; !ok || json.Unmarshal(raw, &method) != nil {
		return true, nil
	}
	if method != "tools/call" {
		return true, nil
	}
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if raw, ok := req["params"]; ok {
		_ = json.Unmarshal(raw, &params)
	}
	id, hasID := req["id"]
	respondError := func(message string) error {
		if !hasID || string(bytes.TrimSpace(id)) == "null" {
			return nil
		}
		return writeOut(jsonRPCErrorLine(id, message))
	}
	if !p.allowed(params.Name) {
		return false, respondError(fmt.Sprintf("tool call blocked by mcp-box policy: %s", params.Name))
	}
	if p.needsApproval(params.Name) {
		if err := p.approveCall(params.Name, params.Arguments); err != nil {
			return false, respondError(err.Error())
		}
	}
	return true, nil
}

func filterToolsResponse(line []byte, p *toolPolicy) ([]byte, bool) {
	if p == nil {
		return line, false
	}
	var msg map[string]json.RawMessage
	if err := json.Unmarshal(bytes.TrimSpace(line), &msg); err != nil {
		return line, false
	}
	resultRaw, ok := msg["result"]
	if !ok {
		return line, false
	}
	var result map[string]json.RawMessage
	if err := json.Unmarshal(resultRaw, &result); err != nil {
		return line, false
	}
	toolsRaw, ok := result["tools"]
	if !ok {
		return line, false
	}
	var tools []json.RawMessage
	if err := json.Unmarshal(toolsRaw, &tools); err != nil {
		return line, false
	}
	kept := make([]json.RawMessage, 0, len(tools))
	for _, raw := range tools {
		var tool struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(raw, &tool); err != nil {
			continue
		}
		if p.allowed(tool.Name) {
			kept = append(kept, raw)
		}
	}
	encodedTools, err := json.Marshal(kept)
	if err != nil {
		return line, false
	}
	result["tools"] = encodedTools
	encodedResult, err := json.Marshal(result)
	if err != nil {
		return line, false
	}
	msg["result"] = encodedResult
	encodedMsg, err := json.Marshal(msg)
	if err != nil {
		return line, false
	}
	return encodedMsg, true
}

func runWithToolPolicy(dockerArgs []string, policy *toolPolicy) error {
	cmd := exec.Command(containerEngine(), dockerArgs...)
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("failed to open container stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("failed to open container stdout: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return err
	}

	var outMu sync.Mutex
	writeOut := func(data []byte) error {
		outMu.Lock()
		defer outMu.Unlock()
		_, err := os.Stdout.Write(data)
		return err
	}

	go func() {
		reader := bufio.NewReader(os.Stdin)
		for {
			line, readErr := reader.ReadBytes('\n')
			if len(line) > 0 {
				forward, writeErr := policy.processClientMessage(line, writeOut)
				if writeErr != nil {
					break
				}
				if forward {
					if _, err := stdin.Write(line); err != nil {
						break
					}
				}
			}
			if readErr != nil {
				break
			}
		}
		_ = stdin.Close()
	}()

	reader := bufio.NewReader(stdout)
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			out := line
			if filtered, changed := filterToolsResponse(line, policy); changed {
				out = append(filtered, '\n')
			}
			if err := writeOut(out); err != nil {
				break
			}
		}
		if readErr != nil {
			break
		}
	}
	return cmd.Wait()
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
	if err := verifyImageDigest(server, cfg.imageDigest); err != nil {
		return err
	}

	workspaceMount := ""
	absWorkspace := ""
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
		absWorkspace = absPath
		workspaceMount = fmt.Sprintf("type=bind,source=%s,target=/workspace", absPath)
		if cfg.workspaceReadonly {
			workspaceMount += ",readonly"
		}
	}

	var secretMounts []string
	var secretKeys []string
	for _, spec := range cfg.secrets {
		key, hostPath, err := parseSecretArg(spec)
		if err != nil {
			return err
		}
		absPath, err := filepath.Abs(hostPath)
		if err != nil {
			return fmt.Errorf("failed to resolve secret path for %s: %w", key, err)
		}
		if strings.Contains(absPath, ",") {
			return fmt.Errorf("secret path for %s must not contain commas", key)
		}
		info, err := os.Stat(absPath)
		if err != nil {
			return fmt.Errorf("secret %s: %w", key, err)
		}
		if info.IsDir() {
			return fmt.Errorf("secret %s: path must be a regular file", key)
		}
		target := "/run/secrets/" + key
		secretMounts = append(secretMounts, fmt.Sprintf("type=bind,source=%s,target=%s,readonly", absPath, target))
		cfg.envs = append(cfg.envs, key+"_FILE="+target)
		secretKeys = append(secretKeys, key)
	}
	sort.Strings(secretKeys)

	dockerArgs := dockerRunArgs(server, cfg, localImageName(server), workspaceMount, secretMounts...)
	policy := newToolPolicy(server, cfg)
	auditPath := resolveAuditLogPath(cfg.auditLog)
	started := time.Now()
	if auditPath != "" {
		ev := auditEvent{
			Time:              started.UTC().Format(time.RFC3339Nano),
			Event:             "start",
			Server:            server,
			Version:           version,
			Profile:           cfg.profile,
			Policy:            cfg.policyPath,
			Network:           cfg.network,
			Workspace:         absWorkspace,
			WorkspaceReadonly: cfg.workspaceReadonly,
			PidsLimit:         cfg.pidsLimit,
			Memory:            cfg.memory,
			CPUs:              cfg.cpus,
			Runtime:           cfg.runtime,
			Image:             localImageName(server),
			ImageDigest:       cfg.imageDigest,
			SecretKeys:        secretKeys,
			AllowTools:        cfg.allowTools,
			DenyTools:         cfg.denyTools,
			ApproveTools:      cfg.approveTools,
		}
		if err := appendAuditEvent(auditPath, ev); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: failed to write audit log %s: %v\n", auditPath, err)
		}
	}

	// Execute the sandbox. With tool restrictions configured, proxy JSON-RPC
	// over stdio to enforce allow/deny/approval before forwarding tool calls.
	var runErr error
	if policy != nil {
		runErr = runWithToolPolicy(dockerArgs, policy)
	} else {
		cmd := exec.Command(containerEngine(), dockerArgs...)
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		runErr = cmd.Run()
	}
	if auditPath != "" {
		exitCode := 0
		errText := ""
		if runErr != nil {
			exitCode = 1
			errText = runErr.Error()
			if exitErr, ok := runErr.(*exec.ExitError); ok {
				exitCode = exitErr.ExitCode()
			}
		}
		ev := auditEvent{
			Time:       time.Now().UTC().Format(time.RFC3339Nano),
			Event:      "exit",
			Server:     server,
			Version:    version,
			ExitCode:   &exitCode,
			DurationMS: time.Since(started).Milliseconds(),
			Error:      errText,
		}
		if err := appendAuditEvent(auditPath, ev); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: failed to write audit log %s: %v\n", auditPath, err)
		}
	}
	return runErr
}

type auditEvent struct {
	Time              string   `json:"time"`
	Event             string   `json:"event"`
	Server            string   `json:"server"`
	Version           string   `json:"version,omitempty"`
	Profile           string   `json:"profile,omitempty"`
	Policy            string   `json:"policy,omitempty"`
	Network           string   `json:"network,omitempty"`
	Workspace         string   `json:"workspace,omitempty"`
	WorkspaceReadonly bool     `json:"workspace_readonly,omitempty"`
	PidsLimit         string   `json:"pids_limit,omitempty"`
	Memory            string   `json:"memory,omitempty"`
	CPUs              string   `json:"cpus,omitempty"`
	Runtime           string   `json:"runtime,omitempty"`
	Image             string   `json:"image,omitempty"`
	ImageDigest       string   `json:"image_digest,omitempty"`
	SecretKeys        []string `json:"secret_keys,omitempty"`
	AllowTools        []string `json:"allow_tools,omitempty"`
	DenyTools         []string `json:"deny_tools,omitempty"`
	ApproveTools      []string `json:"approve_tools,omitempty"`
	ExitCode          *int     `json:"exit_code,omitempty"`
	DurationMS        int64    `json:"duration_ms,omitempty"`
	Error             string   `json:"error,omitempty"`
}

func resolveAuditLogPath(flagValue string) string {
	if flagValue != "" {
		if flagValue == "off" {
			return ""
		}
		return flagValue
	}
	if env := strings.TrimSpace(os.Getenv("MCP_BOX_AUDIT_LOG")); env != "" {
		if env == "off" {
			return ""
		}
		return env
	}
	if state := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); state != "" {
		return filepath.Join(state, "mcp-box", "audit.jsonl")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".local", "state", "mcp-box", "audit.jsonl")
}

func appendAuditEvent(path string, ev auditEvent) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	_, err = f.Write(data)
	return err
}

func parseAuditArgs(args []string) (int, error) {
	tail := 50
	for i := 0; i < len(args); i++ {
		if args[i] == "--tail" && i+1 < len(args) && isValidPidsLimit(args[i+1]) {
			n, _ := strconv.Atoi(args[i+1])
			tail = n
			i++
			continue
		}
		return 0, fmt.Errorf("audit: unknown or invalid argument %q", args[i])
	}
	return tail, nil
}

func tailLines(lines []string, n int) []string {
	if n <= 0 {
		return nil
	}
	if n >= len(lines) {
		return lines
	}
	return lines[len(lines)-n:]
}

func cmdAudit(args []string) error {
	tail, err := parseAuditArgs(args)
	if err != nil {
		return err
	}
	path := resolveAuditLogPath("")
	if path == "" {
		fmt.Println("Audit logging is disabled (MCP_BOX_AUDIT_LOG=off).")
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			fmt.Printf("No audit log at %s.\n", path)
			return nil
		}
		return fmt.Errorf("failed to read audit log %s: %w", path, err)
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		lines = nil
	}
	for _, line := range tailLines(lines, tail) {
		fmt.Println(line)
	}
	return nil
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
	fmt.Println("  - git         (Python FastMCP, read-only Git inspection tools)")
	fmt.Println("  - fetch       (Python Official + SSRF guard, isolated safe web fetcher)")
}

func cmdDoctor() error {
	fmt.Println("mcp-box doctor")
	engine := containerEngine()
	dockerOK := checkDocker() == nil
	if dockerOK {
		versionOut, err := exec.Command(engine, "version", "--format", "{{.Server.Version}}").Output()
		if err == nil && strings.TrimSpace(string(versionOut)) != "" {
			fmt.Printf("  %s: ok (%s)\n", engine, strings.TrimSpace(string(versionOut)))
		} else {
			fmt.Printf("  %s: ok\n", engine)
		}
		if runtimesOut, err := exec.Command(engine, "info", "--format", "{{range $k,$v := .Runtimes}}{{$k}} {{end}}").Output(); err == nil {
			if runtimes := strings.Fields(string(runtimesOut)); len(runtimes) > 0 {
				fmt.Printf("  runtimes: %s\n", strings.Join(runtimes, ", "))
			}
		}
	} else {
		fmt.Printf("  %s: unavailable\n", engine)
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
		return fmt.Errorf("%s daemon is not accessible", engine)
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
	cmd := exec.Command(containerEngine(), args...)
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
	cmd := exec.Command(containerEngine(), "inspect", "--type", "container", container)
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
	cmd := exec.Command(containerEngine(), dockerArgs...)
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
	out, err := exec.Command(containerEngine(), "images", "--format", "{{.Repository}}:{{.Tag}}").Output()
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
		cmd := exec.Command(containerEngine(), "rmi", ref)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("failed to remove %s: %w", ref, err)
		}
	}
	return nil
}

func cosignVerifyArgs(server string) []string {
	identity := `^https://github\.com/lowcache/mcp-box/\.github/workflows/publish-images\.yml@refs/(tags/v.*|heads/main)$`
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
	profile   string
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
		case "--profile":
			if i+1 >= len(args) {
				return configOptions{}, fmt.Errorf("config: --profile requires an argument")
			}
			if !isValidProfile(args[i+1]) {
				return configOptions{}, fmt.Errorf("config: profile must be one of: readonly, dev, trusted, internet-off, internet-on (got %q)", args[i+1])
			}
			opts.profile = args[i+1]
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

func buildServerArgs(server, workspace, profile string) ([]string, error) {
	if !isSupportedServer(server) {
		return nil, fmt.Errorf("unknown MCP server: '%s'", server)
	}
	args := []string{"run", server}
	if profile != "" {
		args = append(args, "--profile", profile)
	}
	args = append(args, "--workspace", workspace)
	if server == "sqlite" {
		args = append(args, "--", "--db", "/workspace/db.sqlite")
	} else if server == "filesystem" {
		args = append(args, "--", "/workspace")
	}
	return args, nil
}

func buildClientConfig(server, executablePath string, opts configOptions) (any, error) {
	args, err := buildServerArgs(server, opts.workspace, opts.profile)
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

func configTarget(client string) string {
	switch client {
	case "cursor":
		return "'.cursor/mcp.json'"
	case "vscode":
		return "'.vscode/mcp.json'"
	default:
		return "'claude_desktop_config.json' or '.mcp.json'"
	}
}

func parseSpecConfigArgs(args []string) (string, error) {
	client := "claude"
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--client":
			if i+1 >= len(args) {
				return "", fmt.Errorf("config: --client requires an argument")
			}
			client = args[i+1]
			switch client {
			case "claude", "cursor", "vscode":
			default:
				return "", fmt.Errorf("config: client must be one of: claude, cursor, vscode (got %q)", client)
			}
			i++
		default:
			return "", fmt.Errorf("config: unknown option %q", args[i])
		}
	}
	return client, nil
}

type composeServer struct {
	Type              string   `json:"type"`
	Workspace         string   `json:"workspace"`
	Profile           string   `json:"profile"`
	WorkspaceReadonly *bool    `json:"workspace_readonly"`
	Network           string   `json:"network"`
	Env               []string `json:"env"`
	Secrets           []string `json:"secrets"`
	PidsLimit         string   `json:"pids_limit"`
	Memory            string   `json:"memory"`
	CPUs              string   `json:"cpus"`
	Runtime           string   `json:"runtime"`
	ImageDigest       string   `json:"image_digest"`
	AllowTools        []string `json:"allow_tools"`
	DenyTools         []string `json:"deny_tools"`
	ApproveTools      []string `json:"approve_tools"`
	ApprovalHook      string   `json:"approval_hook"`
	Args              []string `json:"args"`
}

type composeSpec struct {
	Servers map[string]composeServer `json:"servers"`
}

func isValidServerAlias(alias string) bool {
	if alias == "" || strings.HasPrefix(alias, "-") {
		return false
	}
	for _, r := range alias {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '.' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func readComposeSpec(path string) (*composeSpec, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read spec file %s: %w", path, err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var spec composeSpec
	if err := dec.Decode(&spec); err != nil {
		return nil, fmt.Errorf("invalid spec file %s: %w", path, err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, fmt.Errorf("invalid spec file %s: trailing data", path)
	}
	if len(spec.Servers) == 0 {
		return nil, fmt.Errorf("invalid spec file %s: no servers defined", path)
	}
	baseDir := filepath.Dir(path)
	for alias, srv := range spec.Servers {
		if !isValidServerAlias(alias) {
			return nil, fmt.Errorf("invalid spec file %s: invalid server alias %q", path, alias)
		}
		if !isSupportedServer(srv.Type) {
			return nil, fmt.Errorf("invalid spec file %s: server %q has unknown type %q", path, alias, srv.Type)
		}
		if srv.Profile != "" && !isValidProfile(srv.Profile) {
			return nil, fmt.Errorf("invalid spec file %s: server %q has unknown profile %q", path, alias, srv.Profile)
		}
		if srv.Network != "" && !isValidNetwork(srv.Network) {
			return nil, fmt.Errorf("invalid spec file %s: server %q network must be none or bridge", path, alias)
		}
		if srv.PidsLimit != "" && !isValidPidsLimit(srv.PidsLimit) {
			return nil, fmt.Errorf("invalid spec file %s: server %q pids_limit must be a positive integer", path, alias)
		}
		if srv.Memory != "" && !isValidMemory(srv.Memory) {
			return nil, fmt.Errorf("invalid spec file %s: server %q has invalid memory %q", path, alias, srv.Memory)
		}
		if srv.CPUs != "" && !isValidCPUs(srv.CPUs) {
			return nil, fmt.Errorf("invalid spec file %s: server %q cpus must be a positive number", path, alias)
		}
		if srv.Runtime != "" && !isValidRuntime(srv.Runtime) {
			return nil, fmt.Errorf("invalid spec file %s: server %q has invalid runtime %q", path, alias, srv.Runtime)
		}
		if srv.ImageDigest != "" && !isValidImageDigest(srv.ImageDigest) {
			return nil, fmt.Errorf("invalid spec file %s: server %q has invalid image_digest %q", path, alias, srv.ImageDigest)
		}
		for _, env := range srv.Env {
			if !isValidEnv(env) {
				return nil, fmt.Errorf("invalid spec file %s: server %q env entry must be KEY=VALUE", path, alias)
			}
		}
		normalizedSecrets, err := normalizeSecrets(srv.Secrets, baseDir)
		if err != nil {
			return nil, fmt.Errorf("invalid spec file %s: server %q: %w", path, alias, err)
		}
		srv.Secrets = normalizedSecrets
		if err := validateToolList("spec "+path+" server "+alias, append(append([]string{}, srv.AllowTools...), append(append([]string{}, srv.DenyTools...), srv.ApproveTools...)...)); err != nil {
			return nil, err
		}
		if (len(srv.ApproveTools) > 0) != (srv.ApprovalHook != "") {
			return nil, fmt.Errorf("invalid spec file %s: server %q approve_tools and approval_hook must be set together", path, alias)
		}
		if srv.Workspace != "" && !filepath.IsAbs(srv.Workspace) {
			srv.Workspace = filepath.Join(baseDir, srv.Workspace)
		}
		spec.Servers[alias] = srv
	}
	return &spec, nil
}

func composeServerArgs(srv composeServer) []string {
	args := []string{"run", srv.Type}
	if srv.Profile != "" {
		args = append(args, "--profile", srv.Profile)
	}
	if srv.Workspace != "" {
		args = append(args, "--workspace", srv.Workspace)
	}
	if srv.WorkspaceReadonly != nil && *srv.WorkspaceReadonly {
		args = append(args, "--workspace-readonly")
	}
	if srv.Network != "" {
		args = append(args, "--network", srv.Network)
	}
	for _, env := range srv.Env {
		args = append(args, "--env", env)
	}
	for _, secret := range srv.Secrets {
		args = append(args, "--secret", secret)
	}
	if srv.PidsLimit != "" {
		args = append(args, "--pids-limit", srv.PidsLimit)
	}
	if srv.Memory != "" {
		args = append(args, "--memory", srv.Memory)
	}
	if srv.CPUs != "" {
		args = append(args, "--cpus", srv.CPUs)
	}
	if srv.Runtime != "" {
		args = append(args, "--runtime", srv.Runtime)
	}
	if srv.ImageDigest != "" {
		args = append(args, "--image-digest", srv.ImageDigest)
	}
	if len(srv.AllowTools) > 0 {
		args = append(args, "--allow-tools", strings.Join(srv.AllowTools, ","))
	}
	if len(srv.DenyTools) > 0 {
		args = append(args, "--deny-tools", strings.Join(srv.DenyTools, ","))
	}
	if len(srv.ApproveTools) > 0 {
		args = append(args, "--approve-tools", strings.Join(srv.ApproveTools, ","))
	}
	if srv.ApprovalHook != "" {
		args = append(args, "--approval-hook", srv.ApprovalHook)
	}
	if srv.Type == "sqlite" && len(srv.Args) == 0 {
		args = append(args, "--", "--db", "/workspace/db.sqlite")
	} else if srv.Type == "filesystem" && len(srv.Args) == 0 {
		args = append(args, "--", "/workspace")
	} else if len(srv.Args) > 0 {
		args = append(args, "--")
		args = append(args, srv.Args...)
	}
	return args
}

func buildComposeConfig(spec *composeSpec, executablePath, client string) (any, error) {
	if client == "" {
		client = "claude"
	}
	names := make([]string, 0, len(spec.Servers))
	for alias := range spec.Servers {
		names = append(names, alias)
	}
	sort.Strings(names)
	switch client {
	case "claude", "cursor":
		servers := map[string]mcpServerConfig{}
		for _, alias := range names {
			servers["mcp-box-"+alias] = mcpServerConfig{Command: executablePath, Args: composeServerArgs(spec.Servers[alias])}
		}
		return clientConfig{McpServers: servers}, nil
	case "vscode":
		servers := map[string]vscodeServerConfig{}
		for _, alias := range names {
			servers["mcp-box-"+alias] = vscodeServerConfig{Type: "stdio", Command: executablePath, Args: composeServerArgs(spec.Servers[alias])}
		}
		return vscodeConfig{Servers: servers}, nil
	default:
		return nil, fmt.Errorf("config: client must be one of: claude, cursor, vscode (got %q)", client)
	}
}

func cmdConfigSpec(specPath string, args []string) error {
	client, err := parseSpecConfigArgs(args)
	if err != nil {
		return err
	}
	executablePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("failed to get absolute executable path: %w", err)
	}
	spec, err := readComposeSpec(specPath)
	if err != nil {
		return err
	}
	cfg, err := buildComposeConfig(spec, executablePath, client)
	if err != nil {
		return err
	}
	out, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal JSON: %w", err)
	}
	fmt.Printf("Add the following snippet to %s:\n\n%s\n", configTarget(client), out)
	return nil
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

	target := configTarget(opts.client)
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
	case "audit":
		if err := cmdAudit(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	case "digest":
		if len(os.Args) != 3 {
			fmt.Fprintln(os.Stderr, "Error: usage: mcp-box digest <server>")
			os.Exit(1)
		}
		if err := cmdDigest(os.Args[2]); err != nil {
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
		var err error
		if os.Args[2] == "--spec" {
			if len(os.Args) < 4 {
				fmt.Fprintln(os.Stderr, "Error: --spec requires a path.")
				os.Exit(1)
			}
			err = cmdConfigSpec(os.Args[3], os.Args[4:])
		} else {
			err = cmdConfig(os.Args[2], os.Args[3:])
		}
		if err != nil {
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
