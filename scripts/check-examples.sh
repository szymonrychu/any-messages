#!/usr/bin/env bash
# Every any-messages config under examples/ must pass `config validate`.
# Usage: scripts/check-examples.sh <any-messages binary>
set -euo pipefail
bin=$(cd "$(dirname "$1")" && pwd)/$(basename "$1")
cd "$(git rev-parse --show-toplevel)/examples"
HOME=$(mktemp -d)
export HOME
while IFS= read -r f; do
  echo "== $f" >&2
  (cd "$(dirname "$f")" && "$bin" config validate --config "$(basename "$f")")
done < <(find . -name '*.yaml' | sort)
