#!/usr/bin/env bash
# Usage: rename.sh <dir> — rewrites Base crate names to batcher names in .rs/.toml/.md files.
set -euo pipefail
find "$1" -type f \( -name '*.rs' -o -name 'Cargo.toml' -o -name '*.md' \) -print0 | xargs -0 perl -pi -e '
  s/\bbase_batcher_(source|encoder|core|admin|service|cli)\b/batcher_$1/g;
  s/\bbase-batcher-(source|encoder|core|admin|service|cli)\b/batcher-$1/g;
  s/\bbase_common_blobs\b/batcher_blobs/g;    s/\bbase-common-blobs\b/batcher-blobs/g;
  s/\bbase_comp\b/batcher_comp/g;             s/\bbase-comp\b/batcher-comp/g;
  s/\bbase_tx_manager\b/batcher_tx_manager/g; s/\bbase-tx-manager\b/batcher-tx-manager/g;
  s/\bbase_runtime\b/batcher_runtime/g;       s/\bbase-runtime\b/batcher-runtime/g;
  s/\bbase_metrics\b/batcher_metrics/g;       s/\bbase-metrics\b/batcher-metrics/g;
  s/\bbase_retry\b/batcher_retry/g;           s/\bbase-retry\b/batcher-retry/g;
  s/\bbase_balance_monitor\b/batcher_balance_monitor/g; s/\bbase-balance-monitor\b/batcher-balance-monitor/g;
'
# Mantle's workspace defines no `workspace.package.version`, and its default license
# ("MIT OR Apache-2.0") is not the ported code's: pin both per crate.
find "$1" -type f -name 'Cargo.toml' -print0 | xargs -0 perl -pi -e '
  s/^version\.workspace = true$/version = "0.1.0"/;
  s/^license\.workspace = true$/license = "MIT"/;
'
