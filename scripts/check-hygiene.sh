#!/usr/bin/env bash
# Project hygiene gate: no URL host outside example domains, loopback and a short
# list of public sites; no module of the owner besides any-messages itself; project
# files, mise tasks exist; every action is
# pinned by SHA. Usage: scripts/check-hygiene.sh (from anywhere inside the repo)
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
fail=0
bad() { echo "hygiene: $*" >&2; fail=1; }

# Hosts in tracked text files. github.com and the registries are limited to the
# owner paths this project uses; Go module paths in .go, go.mod and go.sum are
# covered by `go list -m all` below and the licenses job.
public='www.apache.org|json-schema.org'
allowed_paths='github\.com/(szymonrychu/any-messages|gitleaks/gitleaks|google/go-licenses|segmentio/asm)|ghcr\.io/szymonrychu/(any-messages|charts)|docker\.io/example/|gcr\.io/distroless/'
scan() { git ls-files -z -- . ':!*_test.go' "$@" | xargs -0 grep -IhoE "$pat" | sort -u; }
host_of() { sed -E 's#^https?://##; s#[/?\#].*##; s#.*@##; s#[^A-Za-z0-9.-].*##'; }
pat='https?://[^][[:space:]"'"'"'<>()`]+'
for h in $(scan | host_of | sort -u); do
  case $h in
    localhost | 127.0.0.1 | 0.0.0.0 | example.com | *.example.com | *.invalid | github.com | api.github.com | codeload.github.com | ghcr.io | docker.io | gcr.io) ;;
    *) printf '%s\n' "$h" | grep -qxE "$public" || bad "host $h is neither an example domain nor an allowed public site" ;;
  esac
done
pat='(ghcr\.io|docker\.io|quay\.io|gcr\.io|public\.ecr\.aws|registry[A-Za-z0-9.-]*\.[a-z]+|github\.com)/[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)?'
for r in $(scan ':!*.go' ':!go.mod' ':!go.sum'); do
  printf '%s\n' "$r" | grep -qE "^($allowed_paths)" || bad "reference $r is not an allowed registry or owner path"
done

mod=$(go list -m)
others=$(go list -m all | awk '{print $1}' | grep -E '^github\.com/szymonrychu/' | grep -vx "$mod" || true)
[ -z "$others" ] || bad "depends on sibling modules: $others"

for f in LICENSE AGENTS.md MEMORY.md ROADMAP.md CHANGELOG.md mise.toml; do
  [ -s "$f" ] || bad "$f missing"
done
for t in install test test:critical lint fmt; do
  grep -qE "^\[tasks\.\"?$t\"?\]" mise.toml || bad "mise task $t missing"
done

unpinned=$(grep -hE '^\s*-?\s*uses:' .github/workflows/*.yml | grep -vE '@[0-9a-f]{40}( |$)' || true)
[ -z "$unpinned" ] || bad "actions not pinned by SHA: $unpinned"

[ "$fail" = 0 ] && echo "hygiene ok"
exit "$fail"
