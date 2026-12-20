#!/usr/bin/env bash
# Chart check: exactly one chart, lint and template pass for the default and the
# Postgres+Ingress values, the chart renders no Secret object, and the guards
# refuse unsafe combinations. Needs helm only (no cluster).
set -euo pipefail

chart=charts/any-messages
pg=$chart/ci/postgres-ingress-values.yaml
base="--set insecure=true"

n=$(git ls-files | grep -Ec '(^|/)Chart\.yaml$' || true)
[ "$n" = 1 ] || { echo "want exactly one chart, found $n" >&2; exit 1; }

for args in "" "-f $pg"; do
  # shellcheck disable=SC2086
  helm lint --strict $chart $args
  # shellcheck disable=SC2086
  out=$(helm template rel $chart $args)
  if grep -q '^kind: Secret$' <<<"$out"; then
    echo "chart renders a Secret; secrets are referenced by name only" >&2
    exit 1
  fi
done

out=$(helm template rel $chart -f $pg)
grep -q '^kind: Ingress$' <<<"$out" || { echo "ingress values rendered no Ingress" >&2; exit 1; }
grep -q 'secretKeyRef' <<<"$out" || { echo "postgres values reference no Secret" >&2; exit 1; }
grep -q 'path: /readyz' <<<"$out" || { echo "readiness probe missing" >&2; exit 1; }
grep -q 'imagePullSecrets:' <<<"$out" || { echo "imagePullSecrets values rendered no imagePullSecrets" >&2; exit 1; }
grep -q 'enableServiceLinks: false' <<<"$out" || { echo "pod spec must set enableServiceLinks: false" >&2; exit 1; }
grep -q 'name: migrate' <<<"$out" || { echo "postgres values rendered no migrate initContainer" >&2; exit 1; }
grep -q '^kind: NetworkPolicy$' <<<"$out" || { echo "networkPolicy values rendered no NetworkPolicy" >&2; exit 1; }
grep -q -- '- worker' <<<"$out" || { echo "deliver values did not add the worker role" >&2; exit 1; }
grep -q 'automountServiceAccountToken: false' <<<"$out" || { echo "pod spec must not automount a ServiceAccount token" >&2; exit 1; }
init=$(helm template rel $chart -f $pg --set config.tenancy.feed.url=https://feed.example.com/projects | sed -n '/initContainers:/,/^      containers:/p')
grep -q 'ANY_MESSAGES_TENANCY__FEED__TOKEN_FILE' <<<"$init" || { echo "migrate initContainer lacks the feed token env" >&2; exit 1; }
grep -q 'mountPath: /var/run/secrets/any-agents-projects' <<<"$init" || { echo "migrate initContainer lacks the feed token mount" >&2; exit 1; }
out=$(helm template rel $chart)
! grep -q -- '- worker' <<<"$out" || { echo "default values turned on the worker role" >&2; exit 1; }
! grep -q 'name: migrate' <<<"$out" || { echo "sqlite values rendered a migrate initContainer" >&2; exit 1; }

must_fail() {
  if helm template rel $chart $base "$@" >/dev/null 2>&1; then
    echo "expected failure: $*" >&2
    exit 1
  fi
}
must_fail --set ingress.enabled=true
must_fail --set database.driver=postgres
must_fail --set replicaCount=2
must_fail --set unknown=1
must_fail --set networkPolicy.enabled=true
must_fail --set "config.auth.agent_clients.x=agents (reviewer)"
echo "chart ok"
