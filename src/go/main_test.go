package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestIsSupportedServer(t *testing.T) {
	for _, s := range supportedServers {
		if !isSupportedServer(s) {
			t.Errorf("isSupportedServer(%q) = false, want true", s)
		}
	}
	for _, s := range []string{"", "postgres", "Shell", "sqlite ", "unknown"} {
		if isSupportedServer(s) {
			t.Errorf("isSupportedServer(%q) = true, want false", s)
		}
	}
}

func TestDefaultNetwork(t *testing.T) {
	if got := defaultNetwork("fetch"); got != "bridge" {
		t.Errorf("defaultNetwork(fetch) = %q, want bridge", got)
	}
	for _, s := range []string{"sqlite", "shell", "filesystem"} {
		if got := defaultNetwork(s); got != "none" {
			t.Errorf("defaultNetwork(%q) = %q, want none", s, got)
		}
	}
}

func TestParseRunArgs(t *testing.T) {
	tests := []struct {
		name    string
		server  string
		args    []string
		want    runConfig
		wantErr bool
	}{
		{
			name:   "defaults: isolated server gets no network and resource limits",
			server: "sqlite",
			args:   nil,
			want: runConfig{
				network:   "none",
				pidsLimit: defaultPidsLimit,
				memory:    defaultMemory,
				cpus:      defaultCPUs,
			},
		},
		{
			name:   "fetch defaults to bridge network",
			server: "fetch",
			args:   nil,
			want: runConfig{
				network:   "bridge",
				pidsLimit: defaultPidsLimit,
				memory:    defaultMemory,
				cpus:      defaultCPUs,
			},
		},
		{
			name:   "workspace long flag",
			server: "sqlite",
			args:   []string{"--workspace", "/tmp/db"},
			want: runConfig{
				workspace: "/tmp/db",
				network:   "none",
				pidsLimit: defaultPidsLimit,
				memory:    defaultMemory,
				cpus:      defaultCPUs,
			},
		},
		{
			name:   "workspace short flag",
			server: "sqlite",
			args:   []string{"-w", "/tmp/db"},
			want: runConfig{
				workspace: "/tmp/db",
				network:   "none",
				pidsLimit: defaultPidsLimit,
				memory:    defaultMemory,
				cpus:      defaultCPUs,
			},
		},
		{
			name:   "explicit network overrides default",
			server: "fetch",
			args:   []string{"--network", "none"},
			want: runConfig{
				network:   "none",
				pidsLimit: defaultPidsLimit,
				memory:    defaultMemory,
				cpus:      defaultCPUs,
			},
		},
		{
			name:   "bridge is accepted for a normally isolated server",
			server: "shell",
			args:   []string{"-n", "bridge"},
			want: runConfig{
				network:   "bridge",
				pidsLimit: defaultPidsLimit,
				memory:    defaultMemory,
				cpus:      defaultCPUs,
			},
		},
		{
			name:    "host network is rejected",
			server:  "shell",
			args:    []string{"--network", "host"},
			wantErr: true,
		},
		{
			name:    "container network is rejected",
			server:  "shell",
			args:    []string{"--network", "container:other"},
			wantErr: true,
		},
		{
			name:    "empty network is rejected",
			server:  "shell",
			args:    []string{"--network", ""},
			wantErr: true,
		},
		{
			name:   "multiple env vars accumulate",
			server: "shell",
			args:   []string{"-e", "FOO=1", "--env", "BAR=a=b"},
			want: runConfig{
				network:   "none",
				envs:      []string{"FOO=1", "BAR=a=b"},
				pidsLimit: defaultPidsLimit,
				memory:    defaultMemory,
				cpus:      defaultCPUs,
			},
		},
		{
			name:    "env without equals is rejected",
			server:  "shell",
			args:    []string{"-e", "HOME"},
			wantErr: true,
		},
		{
			name:    "env with empty key is rejected",
			server:  "shell",
			args:    []string{"-e", "=value"},
			wantErr: true,
		},
		{
			name:   "entrypoint parsed",
			server: "shell",
			args:   []string{"--entrypoint", "bash", "--", "-c", "id"},
			want: runConfig{
				network:    "none",
				entrypoint: "bash",
				pidsLimit:  defaultPidsLimit,
				memory:     defaultMemory,
				cpus:       defaultCPUs,
				serverArgs: []string{"-c", "id"},
			},
		},
		{
			name:    "empty entrypoint is rejected",
			server:  "shell",
			args:    []string{"--entrypoint", ""},
			wantErr: true,
		},
		{
			name:   "resource limits override defaults",
			server: "sqlite",
			args:   []string{"--pids-limit", "64", "--memory", "512m", "--cpus", "1.5"},
			want: runConfig{
				network:   "none",
				pidsLimit: "64",
				memory:    "512m",
				cpus:      "1.5",
			},
		},
		{
			name:   "memory suffix is case-insensitive",
			server: "sqlite",
			args:   []string{"--memory", "2G"},
			want: runConfig{
				network:   "none",
				pidsLimit: defaultPidsLimit,
				memory:    "2G",
				cpus:      defaultCPUs,
			},
		},
		{
			name:    "zero pids-limit is rejected",
			server:  "sqlite",
			args:    []string{"--pids-limit", "0"},
			wantErr: true,
		},
		{
			name:    "non-numeric pids-limit is rejected",
			server:  "sqlite",
			args:    []string{"--pids-limit", "many"},
			wantErr: true,
		},
		{
			name:    "zero memory is rejected",
			server:  "sqlite",
			args:    []string{"--memory", "0"},
			wantErr: true,
		},
		{
			name:    "malformed memory is rejected",
			server:  "sqlite",
			args:    []string{"--memory", "1.5g"},
			wantErr: true,
		},
		{
			name:    "zero cpus is rejected",
			server:  "sqlite",
			args:    []string{"--cpus", "0"},
			wantErr: true,
		},
		{
			name:    "non-numeric cpus is rejected",
			server:  "sqlite",
			args:    []string{"--cpus", "two"},
			wantErr: true,
		},
		{
			name:   "double-dash forwards remaining args verbatim",
			server: "sqlite",
			args:   []string{"-w", "/tmp/db", "--", "--db", "/workspace/test.db"},
			want: runConfig{
				workspace:  "/tmp/db",
				network:    "none",
				pidsLimit:  defaultPidsLimit,
				memory:     defaultMemory,
				cpus:       defaultCPUs,
				serverArgs: []string{"--db", "/workspace/test.db"},
			},
		},
		{
			name:   "flags after double-dash are not interpreted as options",
			server: "shell",
			args:   []string{"--", "--network", "bridge", "-w", "x"},
			want: runConfig{
				network:    "none",
				pidsLimit:  defaultPidsLimit,
				memory:     defaultMemory,
				cpus:       defaultCPUs,
				serverArgs: []string{"--network", "bridge", "-w", "x"},
			},
		},
		{
			name:    "unknown option errors",
			server:  "sqlite",
			args:    []string{"--bogus"},
			wantErr: true,
		},
		{
			name:    "workspace without value errors",
			server:  "sqlite",
			args:    []string{"--workspace"},
			wantErr: true,
		},
		{
			name:    "network without value errors",
			server:  "sqlite",
			args:    []string{"-n"},
			wantErr: true,
		},
		{
			name:    "env without value errors",
			server:  "sqlite",
			args:    []string{"-e"},
			wantErr: true,
		},
		{
			name:    "pids-limit without value errors",
			server:  "sqlite",
			args:    []string{"--pids-limit"},
			wantErr: true,
		},
		{
			name:    "memory without value errors",
			server:  "sqlite",
			args:    []string{"--memory"},
			wantErr: true,
		},
		{
			name:    "cpus without value errors",
			server:  "sqlite",
			args:    []string{"--cpus"},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseRunArgs(tt.server, tt.args)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseRunArgs(%q, %v) = %+v, want error", tt.server, tt.args, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseRunArgs(%q, %v) unexpected error: %v", tt.server, tt.args, err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("parseRunArgs(%q, %v) = %+v, want %+v", tt.server, tt.args, got, tt.want)
			}
		})
	}
}

func TestParseRunArgsEnvFile(t *testing.T) {
	cfg, err := parseRunArgs("sqlite", []string{"--env-file", "/tmp/a.env", "--env-file", "/tmp/b.env"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !reflect.DeepEqual(cfg.envFiles, []string{"/tmp/a.env", "/tmp/b.env"}) {
		t.Errorf("envFiles = %v, want [/tmp/a.env /tmp/b.env]", cfg.envFiles)
	}
	for _, args := range [][]string{{"--env-file"}, {"--env-file", ""}} {
		if _, err := parseRunArgs("sqlite", args); err == nil {
			t.Errorf("parseRunArgs(%v) expected error", args)
		}
	}
}

func TestImageNaming(t *testing.T) {
	old := version
	t.Cleanup(func() { version = old })

	tests := []struct {
		version      string
		wantTag      string
		wantLocal    string
		wantRegistry string
		wantFlake    string
	}{
		{
			version:      "dev",
			wantTag:      "latest",
			wantLocal:    "mcp-box-sqlite:latest",
			wantRegistry: "ghcr.io/lowcache/mcp-box-sqlite:latest",
			wantFlake:    ".#sqlite",
		},
		{
			version:      "1.1.0",
			wantTag:      "1.1.0",
			wantLocal:    "mcp-box-sqlite:1.1.0",
			wantRegistry: "ghcr.io/lowcache/mcp-box-sqlite:1.1.0",
			wantFlake:    "github:lowcache/mcp-box/v1.1.0#sqlite",
		},
		{
			version:      "v1.1.0",
			wantTag:      "1.1.0",
			wantLocal:    "mcp-box-sqlite:1.1.0",
			wantRegistry: "ghcr.io/lowcache/mcp-box-sqlite:1.1.0",
			wantFlake:    "github:lowcache/mcp-box/v1.1.0#sqlite",
		},
	}

	for _, tt := range tests {
		version = tt.version
		if got := imageTag(); got != tt.wantTag {
			t.Errorf("version %q: imageTag() = %q, want %q", tt.version, got, tt.wantTag)
		}
		if got := localImageName("sqlite"); got != tt.wantLocal {
			t.Errorf("version %q: localImageName() = %q, want %q", tt.version, got, tt.wantLocal)
		}
		if got := registryImageName("sqlite"); got != tt.wantRegistry {
			t.Errorf("version %q: registryImageName() = %q, want %q", tt.version, got, tt.wantRegistry)
		}
		if got := flakeImageRef("sqlite"); got != tt.wantFlake {
			t.Errorf("version %q: flakeImageRef() = %q, want %q", tt.version, got, tt.wantFlake)
		}
	}
}

func TestDockerRunArgs(t *testing.T) {
	cfg, err := parseRunArgs("shell", []string{
		"-e", "FOO=1",
		"--entrypoint", "bash",
		"--", "-c", "id",
	})
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}

	args := dockerRunArgs("shell", cfg, "mcp-box-shell:latest", "type=bind,source=/tmp/ws,target=/workspace")
	joined := strings.Join(args, " ")

	required := []string{
		"--init",
		"--pull=never",
		"--read-only",
		"--tmpfs /tmp:rw,noexec,nosuid,nodev,size=64m",
		"--tmpfs /run:rw,noexec,nosuid,nodev,size=16m",
		"--cap-drop=ALL",
		"--security-opt no-new-privileges:true",
		fmt.Sprintf("--user %d:%d", os.Getuid(), os.Getgid()),
		"--network none",
		"--pids-limit " + defaultPidsLimit,
		"--memory " + defaultMemory,
		"--cpus " + defaultCPUs,
		"--label mcp-box.managed=true",
		"--label mcp-box.server=shell",
		"--label mcp-box.version=" + version,
		"--mount type=bind,source=/tmp/ws,target=/workspace",
		"-e FOO=1",
		"--entrypoint bash",
	}
	for _, want := range required {
		if !strings.Contains(joined, want) {
			t.Errorf("dockerRunArgs missing %q in: %s", want, joined)
		}
	}

	// The image must come after options, and server args after the image.
	imageIdx := -1
	for i, a := range args {
		if a == "mcp-box-shell:latest" {
			imageIdx = i
			break
		}
	}
	if imageIdx == -1 {
		t.Fatalf("image name missing from args: %v", args)
	}
	if got := args[imageIdx+1:]; !reflect.DeepEqual(got, []string{"-c", "id"}) {
		t.Errorf("server args after image = %v, want [-c id]", got)
	}
	entryIdx := -1
	for i, a := range args {
		if a == "--entrypoint" {
			entryIdx = i
		}
	}
	if entryIdx == -1 || entryIdx > imageIdx {
		t.Errorf("--entrypoint must precede image (entrypoint %d, image %d)", entryIdx, imageIdx)
	}
}

func TestBuildClientConfig(t *testing.T) {
	opts := configOptions{workspace: placeholderWorkspace, client: "claude"}
	cfgAny, err := buildClientConfig("sqlite", "/usr/local/bin/mcp-box", opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	cfg := cfgAny.(clientConfig)
	srv, ok := cfg.McpServers["mcp-box-sqlite"]
	if !ok {
		t.Fatalf("missing mcp-box-sqlite key: %+v", cfg)
	}
	if srv.Command != "/usr/local/bin/mcp-box" {
		t.Errorf("command = %q, want /usr/local/bin/mcp-box", srv.Command)
	}
	wantArgs := []string{
		"run", "sqlite",
		"--workspace", placeholderWorkspace,
		"--", "--db", "/workspace/db.sqlite",
	}
	if !reflect.DeepEqual(srv.Args, wantArgs) {
		t.Errorf("args = %v, want %v", srv.Args, wantArgs)
	}

	fsAny, err := buildClientConfig("filesystem", "/bin/mcp-box", configOptions{workspace: "/srv/data", client: "cursor"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	fsArgs := fsAny.(clientConfig).McpServers["mcp-box-filesystem"].Args
	if got := fsArgs[len(fsArgs)-2:]; !reflect.DeepEqual(got, []string{"--", "/workspace"}) {
		t.Errorf("filesystem trailing args = %v, want [-- /workspace]", got)
	}
	if fsArgs[3] != "/srv/data" {
		t.Errorf("workspace arg = %q, want /srv/data", fsArgs[3])
	}

	vsAny, err := buildClientConfig("shell", "/bin/mcp-box", configOptions{workspace: "/srv/data", client: "vscode"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	vs := vsAny.(vscodeConfig)
	vsServer, ok := vs.Servers["mcp-box-shell"]
	if !ok {
		t.Fatalf("missing vscode server entry: %+v", vs)
	}
	if vsServer.Type != "stdio" || vsServer.Command != "/bin/mcp-box" {
		t.Errorf("unexpected vscode server config: %+v", vsServer)
	}

	if _, err := buildClientConfig("nope", "/bin/mcp-box", opts); err == nil {
		t.Error("expected error for unknown server")
	}

	out, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	var round map[string]map[string]struct {
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}
	if err := json.Unmarshal(out, &round); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if _, ok := round["mcpServers"]["mcp-box-sqlite"]; !ok {
		t.Fatalf("expected key mcpServers.mcp-box-sqlite in %s", out)
	}
}

func TestParseConfigArgs(t *testing.T) {
	opts, err := parseConfigArgs(nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if opts.workspace != placeholderWorkspace || opts.client != "claude" {
		t.Errorf("defaults = %+v", opts)
	}
	opts, err = parseConfigArgs([]string{"--workspace", "/tmp/ws", "--client", "vscode"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if opts.workspace != "/tmp/ws" || opts.client != "vscode" {
		t.Errorf("parsed = %+v", opts)
	}
	for _, args := range [][]string{
		{"--client", "emacs"},
		{"--workspace"},
		{"--client"},
		{"--workspace", ""},
		{"--bogus"},
	} {
		if _, err := parseConfigArgs(args); err == nil {
			t.Errorf("parseConfigArgs(%v) expected error", args)
		}
	}
}

func TestReadEnvFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "env")
	content := "# comment\n\nFOO=1\nBAR=a=b\n  BAZ=hello world  \n"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := readEnvFile(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"FOO=1", "BAR=a=b", "BAZ=hello world"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("readEnvFile = %v, want %v", got, want)
	}

	bad := filepath.Join(t.TempDir(), "bad.env")
	if err := os.WriteFile(bad, []byte("FOO\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readEnvFile(bad); err == nil {
		t.Error("expected error for malformed env line")
	}
	if _, err := readEnvFile(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("expected error for missing env file")
	}
}

func TestStaleLocalImages(t *testing.T) {
	images := []string{
		"mcp-box-sqlite:1.0.1",
		"mcp-box-sqlite:1.1.0",
		"mcp-box-shell:latest",
		"ghcr.io/lowcache/mcp-box-fetch:1.0.1",
		"ghcr.io/lowcache/mcp-box-fetch:1.1.0",
		"alpine:latest",
		"mcp-box-filesystem:<none>",
		"mcp-box-empty",
	}
	got := staleLocalImages(images, "1.1.0")
	want := []string{
		"ghcr.io/lowcache/mcp-box-fetch:1.0.1",
		"mcp-box-shell:latest",
		"mcp-box-sqlite:1.0.1",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("staleLocalImages = %v, want %v", got, want)
	}
}

func TestIsValidContainerRef(t *testing.T) {
	for _, ok := range []string{"abc123", "my_container-1.0"} {
		if !isValidContainerRef(ok) {
			t.Errorf("isValidContainerRef(%q) = false, want true", ok)
		}
	}
	for _, bad := range []string{"", "-flag", "--rm", "a b", "a;b", "../x", "x/y"} {
		if isValidContainerRef(bad) {
			t.Errorf("isValidContainerRef(%q) = true, want false", bad)
		}
	}
}

func TestCosignVerifyArgs(t *testing.T) {
	args := cosignVerifyArgs("sqlite")
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"verify",
		"--certificate-identity-regexp",
		"publish-images\\.yml",
		"--certificate-oidc-issuer https://token.actions.githubusercontent.com",
		"ghcr.io/lowcache/mcp-box-sqlite:",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("cosignVerifyArgs missing %q in %s", want, joined)
		}
	}
}

func FuzzParseRunArgs(f *testing.F) {
	seeds := [][]string{
		{},
		{"--network", "none", "--", "--db", "/workspace/db.sqlite"},
		{"-w", "/tmp/ws", "-e", "KEY=VALUE", "--memory", "512m"},
		{"--pids-limit", "64", "--cpus", "1.5", "--env-file", "/tmp/env"},
		{"--network", "host"},
		{"--"},
	}
	for _, s := range seeds {
		f.Add(strings.Join(s, "\x00"))
	}
	f.Fuzz(func(t *testing.T, joined string) {
		var args []string
		if joined != "" {
			args = strings.Split(joined, "\x00")
		}
		cfg, err := parseRunArgs("sqlite", args)
		if err != nil {
			return
		}
		if !isValidNetwork(cfg.network) {
			t.Fatalf("invalid network returned: %q", cfg.network)
		}
		for _, env := range cfg.envs {
			if !isValidEnv(env) {
				t.Fatalf("invalid env returned: %q", env)
			}
		}
	})
}
