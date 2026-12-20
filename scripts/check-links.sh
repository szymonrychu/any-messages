#!/usr/bin/env bash
# Fails when a relative Markdown link in README.md or docs/ points at a file or
# directory that does not exist (a #fragment is stripped, not checked). Handles
# links with a title and links in angle brackets; absolute /path links are
# rejected. External (scheme:) links are not fetched, so no network is needed.
# Fails when no Markdown file or no link is found, so it never passes empty.
# Usage: scripts/check-links.sh [root]   (default: the repository root)
set -euo pipefail
cd "${1:-$(dirname "$0")/..}"

bad=0
files=0
links=0
while IFS= read -r md; do
  files=$((files + 1))
  dir=$(dirname "$md")
  while IFS= read -r raw; do
    links=$((links + 1))
    target=${raw#\](}
    target=${target%)}
    case "$target" in
      \<*) target=${target#<}; target=${target%%>*} ;;
      *) target=${target%% *} ;;
    esac
    case "$target" in *:* | //*) continue ;; esac
    path=${target%%#*}
    case "$path" in
      /*) echo "$md: absolute link not allowed: $target" >&2; bad=1; continue ;;
      '') file=$md ;;
      *) file="$dir/$path" ;;
    esac
    if [ ! -e "$file" ]; then
      echo "$md: broken link: $target" >&2
      bad=1
      continue
    fi
  done < <(grep -oE '\]\((<[^>]+>|[^) ]+)([ ]+"[^"]*")?\)' "$md" | sed -E 's/([ ]+"[^"]*")\)$/)/')
done < <(find README.md docs -name '*.md' | sort)

if [ "$files" -eq 0 ] || [ "$links" -eq 0 ]; then
  echo "check-links: found $files Markdown files and $links links; nothing checked" >&2
  exit 1
fi
[ "$bad" -eq 0 ] && echo "check-links: $links links in $files files ok" >&2
exit "$bad"
