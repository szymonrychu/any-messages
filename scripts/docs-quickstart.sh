#!/usr/bin/env bash
# Runs the fenced code blocks tagged "sh ci" (or "sh $QUICKSTART_TAG") of the
# given Markdown files, in order, so the docs cannot drift from the CLI.
# Blocks run in a scratch directory with any-messages on PATH, so databases never
# land in the repo. Every command of a block counts, not only the last one of
# a pipeline (pipefail, inherit_errexit).
# Usage: scripts/docs-quickstart.sh <any-messages binary> <file.md>...
set -euo pipefail
tag=${QUICKSTART_TAG:-ci}
bin=$(cd "$(dirname "$1")" && pwd)/$(basename "$1")
shift
for md in "$@"; do
  [ -f "$md" ] || { echo "$md: no such file" >&2; exit 1; }
done
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir "$work/bin"
ln -s "$bin" "$work/bin/any-messages"
export PATH="$work/bin:$PATH"
for md in "$@"; do
  md=$(cd "$(dirname "$md")" && pwd)/$(basename "$md")
  awk -v open="\`\`\`sh $tag" '$0 == open {on=1; next} /^```$/{on=0} on' "$md" >"$work/body.sh"
  [ -s "$work/body.sh" ] || { echo "no 'sh $tag' blocks in $md" >&2; exit 1; }
  { echo 'set -euo pipefail; shopt -s inherit_errexit'; cat "$work/body.sh"; } >"$work/block.sh"
  echo "== $md" >&2
  (cd "$work" && bash -x "$work/block.sh")
done
