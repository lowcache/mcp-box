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

func TestParseRunArgsProfilesAndControls(t *testing.T) {
	tests := []struct {
		name            string
		server          string
		args            []string
		wantProfile     string
		wantNetwork     string
		wantWorkspaceRO bool
		wantRuntime     string
		wantAuditLog    string
		wantErr         bool
	}{
		{name: "readonly profile", server: "sqlite", args: []string{"--profile", "readonly"}, wantProfile: "readonly", wantNetwork: "none", wantWorkspaceRO: true},
		{name: "dev profile forces none on fetch", server: "fetch", args: []string{"--profile", "dev"}, wantProfile: "dev", wantNetwork: "none"},
		{name: "internet-off profile forces none on fetch", server: "fetch", args: []string{"-p", "internet-off"}, wantProfile: "internet-off", wantNetwork: "none"},
		{name: "internet-on enables bridge", server: "sqlite", args: []string{"--profile", "internet-on"}, wantProfile: "internet-on", wantNetwork: "bridge"},
		{name: "trusted enables bridge", server: "sqlite", args: []string{"--profile", "trusted"}, wantProfile: "trusted", wantNetwork: "bridge"},
		{name: "explicit network overrides profile", server: "sqlite", args: []string{"--profile", "readonly", "--network", "bridge"}, wantProfile: "readonly", wantNetwork: "bridge", wantWorkspaceRO: true},
		{name: "workspace-readonly flag", server: "shell", args: []string{"--workspace-readonly"}, wantNetwork: "none", wantWorkspaceRO: true},
		{name: "runtime flag", server: "shell", args: []string{"--runtime", "runsc"}, wantNetwork: "none", wantRuntime: "runsc"},
		{name: "audit log flag", server: "shell", args: []string{"--audit-log", "off"}, wantNetwork: "none", wantAuditLog: "off"},
		{name: "invalid profile", server: "shell", args: []string{"--profile", "wide-open"}, wantErr: true},
		{name: "missing profile argument", server: "shell", args: []string{"--profile"}, wantErr: true},
		{name: "missing runtime argument", server: "shell", args: []string{"--runtime"}, wantErr: true},
		{name: "empty runtime", server: "shell", args: []string{"--runtime", ""}, wantErr: true},
		{name: "dash runtime", server: "shell", args: []string{"--runtime", "--privileged"}, wantErr: true},
		{name: "missing audit-log argument", server: "shell", args: []string{"--audit-log"}, wantErr: true},
		{name: "profile followed by double dash", server: "sqlite", args: []string{"--profile", "trusted", "--", "--db", "/workspace/x"}, wantProfile: "trusted", wantNetwork: "bridge"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := parseRunArgs(tt.server, tt.args)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseRunArgs(%q, %v) = %+v, want error", tt.server, tt.args, cfg)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if cfg.profile != tt.wantProfile {
				t.Errorf("profile = %q, want %q", cfg.profile, tt.wantProfile)
			}
			if cfg.network != tt.wantNetwork {
				t.Errorf("network = %q, want %q", cfg.network, tt.wantNetwork)
			}
			if cfg.workspaceReadonly != tt.wantWorkspaceRO {
				t.Errorf("workspaceReadonly = %v, want %v", cfg.workspaceReadonly, tt.wantWorkspaceRO)
			}
			if cfg.runtime != tt.wantRuntime {
				t.Errorf("runtime = %q, want %q", cfg.runtime, tt.wantRuntime)
			}
			if cfg.auditLog != tt.wantAuditLog {
				t.Errorf("auditLog = %q, want %q", cfg.auditLog, tt.wantAuditLog)
			}
		})
	}
}

func TestDockerRunArgsRuntime(t *testing.T) {
	cfg, err := parseRunArgs("shell", []string{"--runtime", "runsc"})
	if err != nil {
		t.Fatal(err)
	}
	args := dockerRunArgs("shell", cfg, "mcp-box-shell:latest", "")
	if !strings.Contains(strings.Join(args, " "), "--runtime runsc") {
		t.Errorf("missing --runtime runsc in %v", args)
	}
}

func TestResolveAuditLogPath(t *testing.T) {
	t.Setenv("MCP_BOX_AUDIT_LOG", "")
	t.Setenv("XDG_STATE_HOME", "/tmp/xdg-state")
	if got := resolveAuditLogPath(""); got != "/tmp/xdg-state/mcp-box/audit.jsonl" {
		t.Errorf("default audit path = %q", got)
	}
	if got := resolveAuditLogPath("off"); got != "" {
		t.Errorf("flag off = %q, want empty", got)
	}
	if got := resolveAuditLogPath("/tmp/custom.jsonl"); got != "/tmp/custom.jsonl" {
		t.Errorf("flag path = %q", got)
	}
	t.Setenv("MCP_BOX_AUDIT_LOG", "/tmp/env.jsonl")
	if got := resolveAuditLogPath(""); got != "/tmp/env.jsonl" {
		t.Errorf("env audit path = %q", got)
	}
	t.Setenv("MCP_BOX_AUDIT_LOG", "off")
	if got := resolveAuditLogPath(""); got != "" {
		t.Errorf("env off = %q, want empty", got)
	}
}

func TestAuditEventsAndTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "audit.jsonl")
	code := 0
	if err := appendAuditEvent(path, auditEvent{Time: "t1", Event: "start", Server: "shell", Network: "none"}); err != nil {
		t.Fatal(err)
	}
	if err := appendAuditEvent(path, auditEvent{Time: "t2", Event: "exit", Server: "shell", ExitCode: &code}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d audit lines, want 2", len(lines))
	}
	var ev auditEvent
	if err := json.Unmarshal([]byte(lines[0]), &ev); err != nil {
		t.Fatal(err)
	}
	if ev.Event != "start" || ev.Server != "shell" {
		t.Errorf("unexpected event: %+v", ev)
	}
	if got := tailLines([]string{"a", "b", "c"}, 2); !reflect.DeepEqual(got, []string{"b", "c"}) {
		t.Errorf("tailLines = %v", got)
	}
	if got, err := parseAuditArgs([]string{"--tail", "5"}); err != nil || got != 5 {
		t.Errorf("parseAuditArgs tail = %d, err=%v", got, err)
	}
	if _, err := parseAuditArgs([]string{"--tail"}); err == nil {
		t.Error("expected error for missing tail value")
	}
}

func TestContainerEngine(t *testing.T) {
	t.Setenv("MCP_BOX_ENGINE", "")
	if got := containerEngine(); got != "docker" {
		t.Errorf("default engine = %q, want docker", got)
	}
	t.Setenv("MCP_BOX_ENGINE", "podman")
	if got := containerEngine(); got != "podman" {
		t.Errorf("engine = %q, want podman", got)
	}
	for _, bad := range []string{"./podman", "-x", "po dman", "pod/man"} {
		t.Setenv("MCP_BOX_ENGINE", bad)
		if got := containerEngine(); got != "docker" {
			t.Errorf("engine(%q) = %q, want docker fallback", bad, got)
		}
	}
}

func TestReadPolicyFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "policy.json")
	valid := `{"profile":"readonly","network":"none","workspace":"ws","workspace_readonly":false,"pids_limit":"128","memory":"512m","cpus":"1.5","runtime":"runsc","audit_log":"off","env":["A=1"],"allow_tools":["run_command"],"deny_tools":["other"],"approve_tools":["run_command"],"approval_hook":"true"}`
	if err := os.WriteFile(path, []byte(valid), 0600); err != nil {
		t.Fatal(err)
	}
	pf, err := readPolicyFile(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if pf.Profile != "readonly" || pf.WorkspaceReadonly == nil || *pf.WorkspaceReadonly {
		t.Errorf("unexpected policy parse: %+v", pf)
	}
	badCases := []string{
		`{"bogus":1}`,
		`{"network":"host"}`,
		`{"profile":"wide-open"}`,
		`{"pids_limit":"0"}`,
		`{"memory":"1.5g"}`,
		`{"cpus":"two"}`,
		`{"runtime":"--privileged"}`,
		`{"env":["NOT_AN_ENV"]}`,
		`{"allow_tools":[""]}`,
		`{"approve_tools":["x"]}`,
		`{"approval_hook":"true"}`,
		`{"network":"none"} trailing`,
	}
	for i, body := range badCases {
		p := filepath.Join(dir, fmt.Sprintf("bad%d.json", i))
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readPolicyFile(p); err == nil {
			t.Errorf("readPolicyFile(%s) expected error", body)
		}
	}
	if _, err := readPolicyFile(filepath.Join(dir, "missing.json")); err == nil {
		t.Error("expected error for missing policy file")
	}
}

func TestParseRunArgsPolicyPrecedence(t *testing.T) {
	dir := t.TempDir()
	policyPath := filepath.Join(dir, "policy.json")
	policyBody := `{
		"profile":"readonly",
		"network":"bridge",
		"workspace":"ws",
		"workspace_readonly":false,
		"pids_limit":"128",
		"memory":"512m",
		"cpus":"1.5",
		"runtime":"runsc",
		"audit_log":"off",
		"env":["POLICY=1"],
		"allow_tools":["run_command","list_tables"],
		"deny_tools":["fetch"],
		"approve_tools":["run_command"],
		"approval_hook":"true"
	}`
	if err := os.WriteFile(policyPath, []byte(policyBody), 0600); err != nil {
		t.Fatal(err)
	}

	cfg, err := parseRunArgs("shell", []string{"--policy", policyPath})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.profile != "readonly" || cfg.network != "bridge" {
		t.Errorf("profile/network = %q/%q, want readonly/bridge", cfg.profile, cfg.network)
	}
	if cfg.workspace != filepath.Join(dir, "ws") {
		t.Errorf("workspace = %q, want policy-dir-relative path", cfg.workspace)
	}
	if cfg.workspaceReadonly {
		t.Error("policy workspace_readonly=false should override readonly profile")
	}
	if cfg.pidsLimit != "128" || cfg.memory != "512m" || cfg.cpus != "1.5" {
		t.Errorf("limits = %q/%q/%q", cfg.pidsLimit, cfg.memory, cfg.cpus)
	}
	if cfg.runtime != "runsc" || cfg.auditLog != "off" {
		t.Errorf("runtime/audit = %q/%q", cfg.runtime, cfg.auditLog)
	}
	if !reflect.DeepEqual(cfg.envs, []string{"POLICY=1"}) {
		t.Errorf("envs = %v", cfg.envs)
	}
	if !reflect.DeepEqual(cfg.allowTools, []string{"run_command", "list_tables"}) ||
		!reflect.DeepEqual(cfg.denyTools, []string{"fetch"}) ||
		!reflect.DeepEqual(cfg.approveTools, []string{"run_command"}) ||
		cfg.approvalHook != "true" {
		t.Errorf("tool policy = %+v", cfg)
	}

	cliCfg, err := parseRunArgs("shell", []string{
		"--policy", policyPath,
		"--profile", "trusted",
		"--network", "none",
		"--workspace", "/tmp/cli-ws",
		"--workspace-readonly",
		"--pids-limit", "64",
		"--runtime", "runc",
		"--audit-log", "/tmp/audit.jsonl",
		"--allow-tools", "other",
		"--deny-tools", "x",
		"--approve-tools", "foo",
		"--approval-hook", "false",
		"--env", "CLI=2",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cliCfg.profile != "trusted" || cliCfg.network != "none" || cliCfg.workspace != "/tmp/cli-ws" || !cliCfg.workspaceReadonly {
		t.Errorf("CLI overrides failed: %+v", cliCfg)
	}
	if cliCfg.pidsLimit != "64" || cliCfg.memory != "512m" || cliCfg.cpus != "1.5" {
		t.Errorf("limits = %q/%q/%q", cliCfg.pidsLimit, cliCfg.memory, cliCfg.cpus)
	}
	if cliCfg.runtime != "runc" || cliCfg.auditLog != "/tmp/audit.jsonl" {
		t.Errorf("runtime/audit = %q/%q", cliCfg.runtime, cliCfg.auditLog)
	}
	if !reflect.DeepEqual(cliCfg.envs, []string{"POLICY=1", "CLI=2"}) {
		t.Errorf("envs order = %v", cliCfg.envs)
	}
	if !reflect.DeepEqual(cliCfg.allowTools, []string{"other"}) ||
		!reflect.DeepEqual(cliCfg.denyTools, []string{"x"}) ||
		!reflect.DeepEqual(cliCfg.approveTools, []string{"foo"}) ||
		cliCfg.approvalHook != "false" {
		t.Errorf("CLI tool overrides failed: %+v", cliCfg)
	}

	for _, args := range [][]string{
		{"--approve-tools", "run_command"},
		{"--approval-hook", "true"},
		{"--allow-tools", ""},
		{"--allow-tools", "a,,b"},
	} {
		if _, err := parseRunArgs("shell", args); err == nil {
			t.Errorf("parseRunArgs(%v) expected error", args)
		}
	}
}

func TestParseRunArgsImageDigest(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	cfg, err := parseRunArgs("shell", []string{"--image-digest", digest})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.imageDigest != digest {
		t.Errorf("imageDigest = %q", cfg.imageDigest)
	}
	for _, bad := range []string{"", "sha256:abc", "sha512:" + strings.Repeat("a", 64), "sha256:" + strings.Repeat("G", 64)} {
		if _, err := parseRunArgs("shell", []string{"--image-digest", bad}); err == nil {
			t.Errorf("image-digest %q expected error", bad)
		}
	}

	dir := t.TempDir()
	policyPath := filepath.Join(dir, "policy.json")
	body := fmt.Sprintf(`{"image_digest":%q}`, digest)
	if err := os.WriteFile(policyPath, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err = parseRunArgs("shell", []string{"--policy", policyPath})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.imageDigest != digest {
		t.Errorf("policy imageDigest = %q", cfg.imageDigest)
	}
	cliDigest := "sha256:" + strings.Repeat("b", 64)
	cfg, err = parseRunArgs("shell", []string{"--policy", policyPath, "--image-digest", cliDigest})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.imageDigest != cliDigest {
		t.Errorf("CLI imageDigest = %q, want %q", cfg.imageDigest, cliDigest)
	}
	badPolicy := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(badPolicy, []byte(`{"image_digest":"bogus"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := parseRunArgs("shell", []string{"--policy", badPolicy}); err == nil {
		t.Error("expected error for invalid policy image_digest")
	}
}

func TestComposeSpecAndConfig(t *testing.T) {
	dir := t.TempDir()
	digest := "sha256:" + strings.Repeat("c", 64)
	specPath := filepath.Join(dir, "mcp-box.json")
	body := fmt.Sprintf(`{
		"servers": {
			"db": {"type":"sqlite","workspace":"./data","profile":"dev","args":["--db","/workspace/app.db"]},
			"repo": {"type":"git","workspace":"./repo","profile":"readonly","network":"none","allow_tools":["git_status","git_log"],"image_digest":%q},
			"files": {"type":"filesystem","workspace":"./files","workspace_readonly":true,"pids_limit":"128","memory":"512m","cpus":"1.5","runtime":"runc","env":["A=1"],"deny_tools":["move_file"],"approve_tools":["read_file"],"approval_hook":"true"}
		}
	}`, digest)
	if err := os.WriteFile(specPath, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	spec, err := readComposeSpec(specPath)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := spec.Servers["db"].Workspace; got != filepath.Join(dir, "data") {
		t.Errorf("db workspace = %q", got)
	}
	if got := spec.Servers["repo"].Workspace; got != filepath.Join(dir, "repo") {
		t.Errorf("repo workspace = %q", got)
	}

	claudeAny, err := buildComposeConfig(spec, "/bin/mcp-box", "claude")
	if err != nil {
		t.Fatal(err)
	}
	claude := claudeAny.(clientConfig)
	if len(claude.McpServers) != 3 {
		t.Fatalf("got %d servers, want 3", len(claude.McpServers))
	}
	dbArgs := claude.McpServers["mcp-box-db"].Args
	if !reflect.DeepEqual(dbArgs[len(dbArgs)-3:], []string{"--", "--db", "/workspace/app.db"}) {
		t.Errorf("db server args = %v", dbArgs)
	}
	repoArgs := claude.McpServers["mcp-box-repo"].Args
	joined := strings.Join(repoArgs, " ")
	for _, want := range []string{"run git", "--profile readonly", "--workspace " + filepath.Join(dir, "repo"), "--network none", "--allow-tools git_status,git_log", "--image-digest " + digest} {
		if !strings.Contains(joined, want) {
			t.Errorf("repo args missing %q in %s", want, joined)
		}
	}
	filesArgs := strings.Join(claude.McpServers["mcp-box-files"].Args, " ")
	for _, want := range []string{"--workspace-readonly", "--pids-limit 128", "--memory 512m", "--cpus 1.5", "--runtime runc", "--env A=1", "--deny-tools move_file", "--approve-tools read_file", "--approval-hook true", "-- /workspace"} {
		if !strings.Contains(filesArgs, want) {
			t.Errorf("files args missing %q in %s", want, filesArgs)
		}
	}

	vscodeAny, err := buildComposeConfig(spec, "/bin/mcp-box", "vscode")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := vscodeAny.(vscodeConfig).Servers["mcp-box-repo"]; !ok {
		t.Error("vscode compose config missing repo server")
	}
	if _, err := buildComposeConfig(spec, "/bin/mcp-box", "emacs"); err == nil {
		t.Error("expected error for unknown client")
	}

	badSpecs := []string{
		`{}`,
		`{"servers":{"a":{"type":"nope"}}}`,
		`{"servers":{"-bad":{"type":"shell"}}}`,
		`{"servers":{"a":{"type":"shell","profile":"wide-open"}}}`,
		`{"servers":{"a":{"type":"shell","network":"host"}}}`,
		`{"servers":{"a":{"type":"shell","approve_tools":["x"]}}}`,
		`{"servers":{"a":{"type":"shell","memory":"1.5g"}}}`,
		`{"servers":{"a":{"type":"shell","image_digest":"bogus"}}}`,
		`{"servers":{"a":{"type":"shell"}},"unknown":1}`,
	}
	for i, bad := range badSpecs {
		p := filepath.Join(dir, fmt.Sprintf("bad%d.json", i))
		if err := os.WriteFile(p, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readComposeSpec(p); err == nil {
			t.Errorf("readComposeSpec(%s) expected error", bad)
		}
	}

	if client, err := parseSpecConfigArgs([]string{"--client", "cursor"}); err != nil || client != "cursor" {
		t.Errorf("parseSpecConfigArgs = %q, %v", client, err)
	}
	if _, err := parseSpecConfigArgs([]string{"--bogus"}); err == nil {
		t.Error("expected error for unknown spec config option")
	}
}

func TestParseRunArgsSecrets(t *testing.T) {
	cfg, err := parseRunArgs("shell", []string{"--secret", "API_KEY=/tmp/key"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !reflect.DeepEqual(cfg.secrets, []string{"API_KEY=/tmp/key"}) {
		t.Errorf("secrets = %v", cfg.secrets)
	}
	for _, bad := range []string{"NOEQ", "=value", "BAD-KEY=/tmp/key", "API_KEY=", "API_KEY=/tmp/a,b", "1BAD=/tmp/key"} {
		if _, err := parseRunArgs("shell", []string{"--secret", bad}); err == nil {
			t.Errorf("secret %q expected error", bad)
		}
	}

	dir := t.TempDir()
	policyPath := filepath.Join(dir, "policy.json")
	if err := os.WriteFile(policyPath, []byte(`{"secrets":["API_KEY=local.key","OTHER=/abs/other"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err = parseRunArgs("shell", []string{"--policy", policyPath})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"API_KEY=" + filepath.Join(dir, "local.key"), "OTHER=/abs/other"}
	if !reflect.DeepEqual(cfg.secrets, want) {
		t.Errorf("policy secrets = %v, want %v", cfg.secrets, want)
	}
	cfg, err = parseRunArgs("shell", []string{"--policy", policyPath, "--secret", "API_KEY=/cli/key"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !reflect.DeepEqual(cfg.secrets, []string{"OTHER=/abs/other", "API_KEY=/cli/key"}) {
		t.Errorf("merged secrets = %v", cfg.secrets)
	}

	specDir := t.TempDir()
	specPath := filepath.Join(specDir, "spec.json")
	if err := os.WriteFile(specPath, []byte(`{"servers":{"a":{"type":"shell","secrets":["API_KEY=local.key"]}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	spec, err := readComposeSpec(specPath)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	args := strings.Join(composeServerArgs(spec.Servers["a"]), " ")
	if !strings.Contains(args, "--secret API_KEY="+filepath.Join(specDir, "local.key")) {
		t.Errorf("compose args missing normalized secret: %s", args)
	}
}

func TestToolPolicyFilterAndMessages(t *testing.T) {
	cfg, err := parseRunArgs("shell", []string{
		"--allow-tools", "run_command,list_tables",
		"--deny-tools", "list_tables",
	})
	if err != nil {
		t.Fatal(err)
	}
	p := newToolPolicy("shell", cfg)
	if !p.allowed("run_command") || p.allowed("list_tables") || p.allowed("other") {
		t.Errorf("allowed() unexpected: %v %v %v", p.allowed("run_command"), p.allowed("list_tables"), p.allowed("other"))
	}

	response := []byte(`{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"run_command"},{"name":"list_tables"},{"name":"other"}],"nextCursor":"x"}}` + "\n")
	filtered, changed := filterToolsResponse(response, p)
	if !changed {
		t.Fatal("expected tools/list response to be filtered")
	}
	var msg struct {
		ID     int `json:"id"`
		Result struct {
			Tools      []struct{ Name string } `json:"tools"`
			NextCursor string                  `json:"nextCursor"`
		} `json:"result"`
	}
	if err := json.Unmarshal(filtered, &msg); err != nil {
		t.Fatal(err)
	}
	if len(msg.Result.Tools) != 1 || msg.Result.Tools[0].Name != "run_command" || msg.Result.NextCursor != "x" {
		t.Errorf("filtered tools = %+v", msg)
	}

	var out []string
	writeOut := func(data []byte) error {
		out = append(out, string(data))
		return nil
	}
	forward, err := p.processClientMessage([]byte(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"list_tables","arguments":{}}}`), writeOut)
	if err != nil {
		t.Fatal(err)
	}
	if forward || len(out) != 1 {
		t.Fatalf("denied call forward=%v out=%v", forward, out)
	}
	var errResp map[string]any
	if err := json.Unmarshal([]byte(out[0]), &errResp); err != nil {
		t.Fatalf("invalid error response: %v", err)
	}
	if errResp["id"].(float64) != 7 || errResp["error"] == nil {
		t.Errorf("unexpected error response: %v", errResp)
	}
	forward, err = p.processClientMessage([]byte(`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"run_command","arguments":{"command":"id"}}}`), writeOut)
	if err != nil || !forward {
		t.Errorf("allowed call forward=%v err=%v", forward, err)
	}
	forward, err = p.processClientMessage([]byte(`{"jsonrpc":"2.0","id":9,"method":"tools/list","params":{}}`), writeOut)
	if err != nil || !forward {
		t.Errorf("tools/list forward=%v err=%v", forward, err)
	}

	// Approval hook allow/deny paths.
	approveCfg, err := parseRunArgs("shell", []string{
		"--approve-tools", "run_command",
		"--approval-hook", "cat >/dev/null",
	})
	if err != nil {
		t.Fatal(err)
	}
	approved := newToolPolicy("shell", approveCfg)
	if forward, err := approved.processClientMessage([]byte(`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"run_command","arguments":{"command":"id"}}}`), writeOut); err != nil || !forward {
		t.Errorf("approved call forward=%v err=%v", forward, err)
	}
	denyCfg, err := parseRunArgs("shell", []string{
		"--approve-tools", "run_command",
		"--approval-hook", "exit 1",
	})
	if err != nil {
		t.Fatal(err)
	}
	denied := newToolPolicy("shell", denyCfg)
	out = nil
	if forward, err := denied.processClientMessage([]byte(`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"run_command","arguments":{"command":"id"}}}`), writeOut); err != nil || forward {
		t.Errorf("rejected call forward=%v err=%v", forward, err)
	}
	if len(out) != 1 || !strings.Contains(out[0], "approval hook rejected") {
		t.Errorf("expected approval denial response, got %v", out)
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
		strings.Join(userArgs(), " "),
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
