# A traditional Nix fallback for non-flake or legacy nix-build invocations.
# The derivation itself lives in package.nix, which the flake calls too.
{
  pkgs ? import <nixpkgs> { },
}:

pkgs.callPackage ./package.nix { }
