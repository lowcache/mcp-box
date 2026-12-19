#!/usr/bin/env bash
#
# smoke.sh — container smoke test for mcp-box.
#
# Builds the CLI, then for each server: builds the OCI image, derives the
# stdio launch args from `mcp-box config <server>`, starts the sandboxed
# server, and speaks newline-delimited JSON-RPC over its stdin/stdout to
# verify initialize + tools/list (and, for sqlite, a tools/call against a
# custom --db path).
#
# Usage: scripts/smoke.sh [server...]   (default: sqlite shell filesystem git fetch)
#
# Requires: Docker running, Nix (for image builds), go, jq.

set -euo pipefail

if [ "$#" -gt 0 ]; then
  servers=("$@")
else
  servers=(sqlite shell filesystem git fetch)
fi

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

FAILED=0
WORKSPACES=()
cleanup() {
  for d in ${WORKSPACES[@]+"${WORKSPACES[@]}"}; do
    rm -rf "$d"
  done
}
trap cleanup EXIT

REASON=""

# expect_id <fd> <id> <outvar>: read lines from fd until one with .id == id.
# Non-matching lines are ignored. Returns nonzero on timeout (60s).
expect_id() {
  local fd=$1 want=$2 outvar=$3 line
  local end=$((SECONDS + 60))
  while [ "$SECONDS" -lt "$end" ]; do
    local remain=$((end - SECONDS))
    local rc=0
    IFS= read -t "$remain" -r line <&"$fd" || rc=$?
    if [ "$rc" -eq 0 ]; then
      if printf '%s' "$line" | jq -e --argjson id "$want" 'select(.id == $id)' >/dev/null 2>&1; then
        printf -v "$outvar" '%s' "$line"
        return 0
      fi
    elif [ "$rc" -le 128 ]; then
      # EOF or read error: the session closed; stop instead of spinning.
      return 1
    fi
  done
  return 1
}

# stop_session <invar> <pid>: close coproc stdin, wait with timeout, kill if needed.
stop_session() {
  local in_fd=$1 pid=$2 i
  exec {in_fd}>&-
  for ((i = 0; i < 100; i++)); do
    kill -0 "$pid" 2>/dev/null || break
    sleep 0.1
  done
  if kill -0 "$pid" 2>/dev/null; then
    kill "$pid" 2>/dev/null || true
  fi
  wait "$pid" 2>/dev/null || true
}

INIT_MSG='{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"smoke","version":"0"}}}'
INITIALIZED_MSG='{"jsonrpc":"2.0","method":"notifications/initialized"}'
LIST_MSG='{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}'
CALL_MSG='{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_tables","arguments":{}}}'

# run_session <args-array-name> <ws> <stderr-mode>: handshake + tools/list.
# Sets REASON and returns nonzero on failure.
run_session() {
  local -n _args=$1
  local _ws=$2 _mode=$3 resp1="" resp2=""
  if [ "$_mode" = "append" ]; then
    coproc SES { ./mcp-box "${_args[@]}" 2>>"$_ws/stderr.log"; }
  else
    coproc SES { ./mcp-box "${_args[@]}" 2>"$_ws/stderr.log"; }
  fi
  local ses_out=${SES[0]} ses_in=${SES[1]} ses_pid=$SES_PID
  printf '%s\n' "$INIT_MSG" >&"$ses_in"
  printf '%s\n' "$INITIALIZED_MSG" >&"$ses_in"
  printf '%s\n' "$LIST_MSG" >&"$ses_in"
  if ! expect_id "$ses_out" 1 resp1; then
    REASON="no initialize response (id 1)"
    stop_session "$ses_in" "$ses_pid"
    return 1
  fi
  if ! printf '%s' "$resp1" | jq -e '.result' >/dev/null 2>&1; then
    REASON="initialize response has no .result"
    stop_session "$ses_in" "$ses_pid"
    return 1
  fi
  if ! expect_id "$ses_out" 2 resp2; then
    REASON="no tools/list response (id 2)"
    stop_session "$ses_in" "$ses_pid"
    return 1
  fi
  if ! printf '%s' "$resp2" | jq -e '.result.tools | type == "array" and length > 0' >/dev/null 2>&1; then
    REASON="tools/list response has empty/missing .result.tools"
    stop_session "$ses_in" "$ses_pid"
    return 1
  fi
  stop_session "$ses_in" "$ses_pid"
  return 0
}

(cd src/go && go build -o ../../mcp-box .)

for s in "${servers[@]}"; do
  REASON=""
  ws=$(mktemp -d)
  WORKSPACES+=("$ws")

  if ! ./mcp-box build "$s" >"$ws/build.log" 2>&1; then
    echo "FAIL $s: build failed"
    tail -n 20 "$ws/build.log"
    FAILED=1
    continue
  fi

  mapfile -t args < <(./mcp-box config "$s" | sed -n '/^{/,$p' | jq -r --arg s "$s" --arg ws "$ws" '.mcpServers["mcp-box-"+$s].args[] | if . == "/absolute/path/to/your/workspace" then $ws else . end')
  if [ "${#args[@]}" -eq 0 ]; then
    echo "FAIL $s: could not parse args from config output"
    FAILED=1
    continue
  fi

  if ! run_session args "$ws" truncate; then
    echo "FAIL $s: $REASON"
    tail -n 20 "$ws/stderr.log" 2>/dev/null || true
    FAILED=1
    continue
  fi

  if [ "$s" = "sqlite" ]; then
    args2=()
    for a in "${args[@]}"; do
      if [ "$a" = "/workspace/db.sqlite" ]; then
        a="/workspace/custom.sqlite"
      fi
      args2+=("$a")
    done
    rm -f "$ws/custom.sqlite"
    coproc SES2 { ./mcp-box "${args2[@]}" 2>>"$ws/stderr.log"; }
    ses2_out=${SES2[0]} ses2_in=${SES2[1]} ses2_pid=$SES2_PID
    printf '%s\n' "$INIT_MSG" >&"$ses2_in"
    printf '%s\n' "$INITIALIZED_MSG" >&"$ses2_in"
    printf '%s\n' "$CALL_MSG" >&"$ses2_in"
    resp3=""
    if ! expect_id "$ses2_out" 3 resp3; then
      REASON="no tools/call response (id 3)"
    elif [ ! -f "$ws/custom.sqlite" ]; then
      REASON="custom.sqlite was not created on the host"
    fi
    stop_session "$ses2_in" "$ses2_pid"
    if [ -n "$REASON" ]; then
      echo "FAIL $s: $REASON"
      tail -n 20 "$ws/stderr.log" 2>/dev/null || true
      FAILED=1
      continue
    fi
  fi

  if [ "$s" = "shell" ]; then
    if ./mcp-box run shell --entrypoint bash -- -c 'touch /etc/naughty' >/dev/null 2>&1; then
      echo "FAIL $s: write to /etc succeeded"
      FAILED=1
      continue
    fi
    if ./mcp-box run shell --entrypoint bash -- -c 'curl -sS -m 5 https://example.com' >/dev/null 2>&1; then
      echo "FAIL $s: network egress succeeded under --network none"
      FAILED=1
      continue
    fi
    uid="$(./mcp-box run shell --entrypoint bash -- -c 'id -u' 2>/dev/null)"
    if [ "$uid" != "$(id -u)" ]; then
      echo "FAIL $s: container uid '$uid' != host uid '$(id -u)'"
      FAILED=1
      continue
    fi

    if ./mcp-box run shell --workspace "$ws" --profile readonly --entrypoint bash -- -c 'touch /workspace/ro-test' >/dev/null 2>&1; then
      echo "FAIL $s: readonly profile allowed a workspace write"
      FAILED=1
      continue
    fi
    if ! ./mcp-box run shell --workspace "$ws" --profile dev --entrypoint bash -- -c 'touch /workspace/rw-test' >/dev/null 2>&1; then
      echo "FAIL $s: dev profile workspace write failed"
      FAILED=1
      continue
    fi
    secret_dir=$(mktemp -d)
    WORKSPACES+=("$secret_dir")
    printf 's3cr3t\n' > "$secret_dir/API_KEY"
    secret_out="$(./mcp-box run shell --secret API_KEY="$secret_dir/API_KEY" --entrypoint bash -- -c 'cat "$API_KEY_FILE"; env | grep -q s3cr3t && echo leaked || true' 2>/dev/null)"
    if [ "$secret_out" != "s3cr3t" ]; then
      echo "FAIL $s: secret mount check failed (got: $secret_out)"
      FAILED=1
      continue
    fi

    ./mcp-box run shell --entrypoint sleep -- 30 >/dev/null 2>&1 &
    bg_pid=$!
    limit_cid=""
    for _ in $(seq 1 50); do
      limit_cid=$(docker ps -q --filter label=mcp-box.managed=true --filter label=mcp-box.server=shell | head -1 || true)
      [ -n "$limit_cid" ] && break
      sleep 0.1
    done
    if [ -z "$limit_cid" ]; then
      echo "FAIL $s: could not find running container to inspect limits"
      kill "$bg_pid" 2>/dev/null || true
      wait "$bg_pid" 2>/dev/null || true
      FAILED=1
      continue
    fi
    limits="$(docker inspect --format '{{.HostConfig.PidsLimit}} {{.HostConfig.Memory}} {{.HostConfig.NanoCpus}} {{.HostConfig.NetworkMode}} {{.HostConfig.ReadonlyRootfs}}' "$limit_cid")"
    docker rm -f "$limit_cid" >/dev/null 2>&1 || true
    wait "$bg_pid" 2>/dev/null || true
    if [ "$limits" != "256 1073741824 2000000000 none true" ]; then
      echo "FAIL $s: unexpected container limits: $limits"
      FAILED=1
      continue
    fi
  fi

  echo "PASS $s"
done

exit "$FAILED"
