# Direct microVM Backend Adoption Plan

## Purpose

Define a concrete path for adding a **direct microVM backend** to `mcp-box` alongside the current
Docker/OCI engine. The goal is stronger isolation for untrusted or prompt-injected MCP servers
without giving up `mcp-box`'s local-first, single-binary, reproducible-image, policy, and audit
properties.

The current container boundary relies on Docker/OCI runtimes (including optional gVisor or Kata
via `--runtime`). A direct microVM backend makes the VM itself the isolation boundary: each MCP
server runs inside a minimal guest with a small device surface and a host-controlled launch,
filesystem, network, and secret path.

## Goals

- Hardware-level isolation per sandbox (guest kernel separate from host kernel).
- Deterministic, verifiable images derived from the existing Nix/OCI image build pipeline.
- Same core UX: `mcp-box run <server> [options]` with profiles, policy files, tool policy,
  secrets, digest pinning, audit events, and client config generation.
- Fast enough startup for MCP stdio lifecycle (target: under 500 ms warm start on Linux KVM).
- Clear fail-closed behavior when microVM prerequisites are unavailable.
- No silent weakening of the Docker backend; backend choice is explicit and auditable.

## Non-goals (initial phase)

- Replacing Docker for all users. Docker remains the default and broadest-compatibility backend.
- Running arbitrary Docker images unchanged by default; curated images first, opt-in custom images
  later.
- Enterprise orchestration, multi-tenant scheduling, or remote cloud execution.
- Windows/macOS parity in the first implementation; platform coverage is staged.

## Candidate backends

| Candidate | Host support | Image/rootfs model | Isolation profile | Tradeoffs |
| :--- | :--- | :--- | :--- | :--- |
| **Firecracker** | Linux with KVM | ext4/erofs rootfs or virtiofs | Minimal VMM/device surface; fast boot | Linux/KVM only; needs image conversion or a guest agent |
| **Cloud Hypervisor** | Linux with KVM | OCI/rootfs images, virtio devices | Modern Rust VMM, wider device support | Larger surface than Firecracker; still Linux/KVM |
| **microsandbox / libkrun** | Linux KVM, macOS Apple Silicon, Windows WHP | OCI-compatible images, snapshot/fork | Library-first local microVMs | External runtime dependency/model; API and lifecycle integration required |
| **QEMU microvm** | Linux KVM | Flexible disk/initrd/virtiofs | Mature, flexible, larger surface | Higher config surface and attack surface than minimal VMMs |

Recommended sequencing:

1. **Linux/KVM first:** Firecracker as the reference backend, with an internal abstraction that
   does not assume Firecracker-specific APIs.
2. **Portability follow-up:** evaluate microsandbox/libkrun for macOS and Windows hosts if
   Firecracker cannot satisfy the platform matrix.
3. Keep Kata/gVisor runtime passthrough (`--runtime`) documented as the low-effort intermediate
   option.

## Architecture

Introduce a backend interface in the Go CLI rather than branching inside run-argument construction.

```text
mcp-box CLI
  ├─ policy/profile/tool/secret/audit layer (backend-independent)
  ├─ Backend interface
  │    ├─ DockerBackend (current OCI path)
  │    ├─ FirecrackerBackend (new direct microVM path)
  │    └─ future Libkrun/microsandboxBackend
  ├─ Image provider
  │    ├─ Nix build -> OCI tar / rootfs artifact
  │    ├─ GHCR pull -> verified digest/signature
  │    └─ rootfs conversion cache (ext4/erofs) keyed by digest
  └─ Guest agent (init inside VM)
       ├─ mounts workspace/secrets over virtiofs or read-only virtio-blk
       ├─ receives stdio JSON-RPC over virtio-console or vsock
       ├─ enforces guest-side limits/timeouts and forwards exit status
       └─ reports lifecycle events to host for audit
```

### Backend interface (conceptual)

- `Prepare(ctx, Request) (Handle, error)` — acquire/verify image artifact, convert/cache rootfs,
  allocate resources, configure mounts/network/secrets.
- `Start(ctx, Handle) (Process, error)` — boot VM, attach stdio channel, start guest agent and
  server process.
- `Wait(ctx, Handle) (ExitStatus, error)` — wait, forward signals, collect exit code.
- `Stop(ctx, Handle) error` — graceful shutdown then force stop.
- `Inspect(ctx, Handle) (Info, error)` — state, limits, backend metadata, image digest.
- `List(ctx) ([]Info, error)` / `Logs(ctx, Handle, opts) (io.Reader, error)` — operations parity.
- `Capabilities() Capabilities` — network modes, workspace RO/RW, secrets, snapshots, TTY/stdio.

The CLI policy/audit/tool layer should only depend on this interface and normalized request
descriptors (`Server`, `WorkspaceMount`, `SecretMount`, `NetworkPolicy`, `Limits`, `ToolPolicy`,
`ImageDigest`, `Entrypoint`, `Args`).

## Image pipeline

1. Build or pull the existing OCI image as today; verify CLI-version match, digest pin, and
   cosign signature where applicable.
2. Export rootfs from the OCI image using the backend's image provider (no shelling out to
   Docker daemons on the microVM path if avoidable).
3. Convert to a microVM-friendly rootfs (ext4/erofs) once per image digest and cache it under the
   user cache directory. Verify cache key = image digest; invalidate on mismatch.
4. Guest init must be read-only root with writable tmpfs mounts equivalent to `/tmp` and `/run`.
5. Preserve Nix reproducibility: rootfs conversion must be deterministic, or at minimum record
   the exact source image digest and conversion parameters in the artifact metadata.

## Filesystem, stdio, and secrets

- **Workspace:** virtiofs (preferred for RO/RW live mounts) or a read-only virtio-blk plus a
  controlled write path; enforce `workspace_readonly` in the VMM device configuration, not only
  inside the guest.
- **Secrets:** inject via read-only virtiofs/guest files or a host-mediated channel; never put
  values in process arguments or container/VM metadata. Preserve the `KEY_FILE` convention where
  the server supports it.
- **MCP stdio:** forward stdin/stdout over a dedicated channel (virtio-console or vsock). Keep
  logs on stderr and never mix backend diagnostics with MCP JSON-RPC stdout.
- **Tool policy:** keep the existing host-side JSON-RPC proxy in front of the backend so
  allow/deny/approval behavior is identical across Docker and microVM backends.

## Networking and egress

- Default to no network device or a TAP-less loopback-only guest.
- For `bridge`/network-enabled profiles, prefer explicitly configured TAP/user-mode networking
  with a host firewall/allowlist and the existing fetch SSRF guard where applicable.
- Block guest access to host loopback, metadata endpoints, private ranges, and the host control
  API by default.
- Document that network enforcement must happen outside the guest, since the guest is untrusted.

## Resource limits and lifecycle

- Map `--pids-limit`, `--memory`, `--cpus` to VMM sizing and cgroup/vCPU limits; reject values
  the backend cannot enforce rather than silently ignoring them.
- Enforce wall-clock timeouts for guest boot and server startup.
- Implement signal forwarding and guaranteed cleanup on CLI exit/crash (PID/VM handle tracking,
  `prune` stale VMs, audit exit events on failure paths).
- Add `doctor` checks for KVM/`/dev/kvm` access, VMM binary presence/version, guest agent
  artifact, rootfs cache, and required kernel modules.

## CLI and policy surface

- Add explicit backend selection: `--backend docker|microvm` (or engine/backend setting), with
  default `docker`; `MCP_BOX_BACKEND` environment override for automation.
- Keep `--runtime` for OCI runtime passthrough; do not overload it for direct microVM backend.
- Add `microvm` fields to policy/spec files only where they differ (e.g. `backend`, `vcpus`,
  `rootfs_cache_dir`); unknown backend values fail closed.
- `doctor`, `ps`, `inspect`, `logs`, `prune`, `verify`, `digest`, `audit` must include backend
  identity and image digest.
- Audit start/exit events record backend, VMM version, guest kernel version, and image digest.

## Security verification plan

Automated and manual checks required before calling the backend production-ready:

- Boundary matrix: read-only root, workspace RO/RW, no network, egress block, host UID/GID/file
  ownership, secret not in metadata, resource limit enforcement, no new privileges.
- Escape/regression tests: guest attempts to reach host devices, `/proc`/`/sys` host paths,
  virtiofs traversal, vsock/console injection, malformed JSON-RPC, oversized output.
- Image supply chain: digest pinning, signature verification, cache poisoning checks (digest
  keyed), corrupted rootfs handling.
- Crash safety: kill CLI during boot/run; verify VM cleanup and no orphaned processes/sockets.
- Fuzz/soak: malformed MCP messages, concurrent starts, repeated start/stop cycles.
- Performance baseline: cold/warm boot latency, memory overhead, CPU overhead on shell/git
  workloads, workspace I/O throughput; compare against Docker and gVisor/Kata baselines.

## Delivery phases and exit criteria

| Phase | Scope | Exit criteria |
| :--- | :--- | :--- |
| 0. Feasibility spike | Prototype Firecracker boot with Nix-built rootfs; stdio echo server | Warm boot under target budget on Linux KVM; rootfs reproducible; documented device model |
| 1. Backend abstraction | Extract Docker path behind backend interface; add `--backend` plumbing and capability reporting | Existing CI/tests pass on Docker; `doctor` reports backend capabilities |
| 2. Minimal microVM run | `microvm` backend for `shell` + `sqlite`; workspace mount; limits; audit/list/stop | MCP initialize/tools/list/call pass for 2 servers; boundary matrix passes |
| 3. Policy/secret parity | Secrets, tool policy proxy, read-only workspace, digest pinning, all servers | Parity test suite passes across Docker and microVM backends |
| 4. Hardening + performance | Egress rules, crash cleanup, fuzz/soak, benchmarks, docs | Security checklist signed off; benchmark report published; known gaps documented |
| 5. Cross-platform evaluation | microsandbox/libkrun feasibility on macOS/Windows; packaging decision | Decision record: supported platforms and installer/workflow impact |

## Risks and mitigations

- **No KVM in CI or on some hosts:** CI runners for microVM tests need `/dev/kvm` (self-hosted
  or nested-virt cloud runners); provide a skip/fail-closed path and keep Docker tests universal.
- **Rootfs conversion complexity:** start with a minimal initramfs/rootfs for curated images;
  cache by image digest; pin conversion tooling versions and hash outputs.
- **Device/network misconfiguration:** default deny; explicit network device only for opted-in
  profiles; validation tests for host-device exposure.
- **Performance regressions:** treat startup and I/O budgets as explicit release gates; keep
  Docker backend default until parity and benchmarks pass.
- **Platform divergence:** avoid Firecracker-specific assumptions in policy/audit; abstract
  capabilities and report unsupported options as errors.

## Open decisions

1. First VMM: Firecracker vs Cloud Hypervisor for Linux; microsandbox/libkrun as portability
   track.
2. Guest transport: virtio-console vs vsock for MCP stdio and lifecycle control.
3. Workspace transport: virtiofs vs virtio-blk (or hybrid for RO/RW).
4. Rootfs format: ext4 vs erofs; conversion toolchain and cache location.
5. Network-enabled profiles: host TAP/firewall implementation vs proxy-only egress.
6. Whether microVM backend ships as built-in Go code plus external VMM binaries or an optional
   plugin/backend binary; packaging impact for Nix and GitHub Releases.
7. Minimum kernel/VMM versions and supported host platforms for the first release.
