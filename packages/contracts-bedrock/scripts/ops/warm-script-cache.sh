#!/bin/sh
# Build the contracts and the graph that forge script checks, including mocks imported by L2Genesis.
# op-deployer never compiles at runtime. Probe each entrypoint with the same flag.
set -eu
cd "$(dirname "$0")/../.."
forge="${FORGE:-forge}"
version=$(sed -n 's/.*"forge": "v\([^"]*\)".*/\1/p' ../../op-deployer/pkg/deployer/forge/version.json)
# RDE can have an older forge on PATH. Follow op-deployer's lookup order
# without downloading a compiler toolchain in a build recipe.
matches_version() {
  [ -n "$version" ] && [ "$("$1" --version 2>/dev/null | awk 'NR==1 {print $3}' | cut -d- -f1)" = "$version" ]
}
if ! matches_version "$forge"; then
  selected=$forge
  forge="$HOME/.op-deployer/cache/forge"
  if ! matches_version "$forge"; then
    echo "Expected forge $version. Checked $selected and $forge." >&2
    for bin in "$selected" "$forge"; do
      actual=$("$bin" --version 2>/dev/null | head -n 1)
      echo "  $bin: ${actual:-unavailable}" >&2
    done
    echo "From the repository root, run 'mise install forge@$version' and 'mise exec forge@$version -- just -f packages/contracts-bedrock/justfile build-no-tests'." >&2
    exit 1
  fi
fi
"$forge" build "$@"

# The strict forge build has already checked warnings. Forge does not persist
# the compile cache with deny=warnings, so write it in this separate pass.
export FOUNDRY_DENY=never
# Start from the whole contract graph. Building scripts alone can select a
# different solc for a library imported by multiple compiler versions.
"$forge" build --skip "/**/test/**"
"$forge" build scripts
scripts=$(find scripts -name '*.s.sol' -exec grep -l 'function runWithBytes' {} +)
test -n "$scripts"
for script in scripts/deploy/Deploy.s.sol $scripts; do
  # Compilation precedes signature validation. Never execute a deployment.
  for mode in "" "--no-compile"; do
    out=$("$forge" script "$script" $mode --sig 'idonotexist()' --skip-simulation 2>&1 || true)
    case "$out" in
      *"is not implemented in your script"*) ;;
      *) printf '%s\n' "$out" >&2; echo "Failed to prepare $script $mode" >&2; exit 1 ;;
    esac
  done
done
