import os
import shutil
import signal
import subprocess
import tempfile

from mcp.server.fastmcp import FastMCP

mcp = FastMCP("shell-sandbox")

COMMAND_TIMEOUT_SECONDS = 60
MAX_OUTPUT_BYTES = 1024 * 1024
BASH = shutil.which("bash") or "/bin/bash"


def _kill_process_group(proc):
    try:
        os.killpg(proc.pid, signal.SIGKILL)
    except (ProcessLookupError, PermissionError):
        pass
    try:
        proc.wait(timeout=5)
    except Exception:
        pass


def _read_capped(stream):
    stream.seek(0)
    data = stream.read(MAX_OUTPUT_BYTES + 1)
    text = data[:MAX_OUTPUT_BYTES].decode("utf-8", errors="replace")
    if len(data) > MAX_OUTPUT_BYTES:
        text += "\n[output truncated]"
    return text


@mcp.tool()
def run_command(command: str) -> str:
    """Execute a bash shell command inside the isolated container sandbox and return stdout/stderr."""
    # Ensure commands run inside the mounted workspace directory if it exists, or /tmp
    cwd = "/workspace" if os.path.exists("/workspace") else "/tmp"

    try:
        with tempfile.TemporaryFile() as stdout_file, tempfile.TemporaryFile() as stderr_file:
            # Output goes to files rather than pipes so background children cannot
            # keep communicate() blocked after bash exits. start_new_session puts
            # the command in its own process group for group-wide cleanup.
            proc = subprocess.Popen(
                [BASH, "-c", command],
                stdin=subprocess.DEVNULL,
                stdout=stdout_file,
                stderr=stderr_file,
                cwd=cwd,
                start_new_session=True,
            )
            timed_out = False
            try:
                returncode = proc.wait(timeout=COMMAND_TIMEOUT_SECONDS)
            except subprocess.TimeoutExpired:
                timed_out = True
                returncode = None
            finally:
                # Kill any children the command left running in the sandbox.
                _kill_process_group(proc)

            if timed_out:
                return f"Error: Command execution timed out after {COMMAND_TIMEOUT_SECONDS} seconds."
            if returncode is None:
                returncode = proc.returncode

            stdout = _read_capped(stdout_file)
            stderr = _read_capped(stderr_file)
            out = ""
            if stdout:
                out += f"STDOUT:\n{stdout}\n"
            if stderr:
                out += f"STDERR:\n{stderr}\n"
            if not stdout and not stderr:
                out += "Command produced no output.\n"
            out += f"Exit Code: {returncode}"
            return out
    except Exception as e:
        return f"Error executing command: {e}"


if __name__ == "__main__":
    mcp.run()
