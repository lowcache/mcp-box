# Canonical package definition. flake.nix and default.nix both call this, so the
# version and build flags are stated once. Previously default.nix carried its own
# derivation that read ./mcp-box -- a shell script that stopped existing when the
# CLI moved to src/go, leaving `nix-build` broken from v1.0.0 onward while the
# flake kept working.
{
  lib,
  buildGoModule,
  makeBinaryWrapper,
  docker,
}:

buildGoModule rec {
  pname = "mcp-box";
  version = "1.1.0";

  src = ./src/go;

  # go.mod declares no requirements; the CLI is standard library only.
  vendorHash = null;

  nativeBuildInputs = [ makeBinaryWrapper ];

  # Stamp the version into the binary so `mcp-box --version` reports what this
  # derivation actually built, rather than a constant someone has to remember
  # to bump in a second place.
  ldflags = [
    "-s"
    "-w"
    "-X main.version=${version}"
  ];

  # mcp-box shells out to docker for every build/run; the wrapper keeps that
  # working outside a shell that already has it on PATH.
  postInstall = ''
    wrapProgram $out/bin/mcp-box \
      --prefix PATH : ${lib.makeBinPath [ docker ]}
  '';

  doInstallCheck = true;
  installCheckPhase = ''
    runHook preInstallCheck
    got="$($out/bin/mcp-box --version)"
    if [ "$got" != "mcp-box ${version}" ]; then
      echo "mcp-box: --version says '$got', expected 'mcp-box ${version}'" >&2
      exit 1
    fi
    runHook postInstallCheck
  '';

  meta = {
    description = "Run MCP servers inside locked-down Docker sandboxes";
    homepage = "https://github.com/lowcache/mcp-box";
    license = lib.licenses.mit;
    mainProgram = "mcp-box";
    platforms = lib.platforms.linux;
  };
}
