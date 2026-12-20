{{- define "any-messages.fullname" -}}
{{- if contains .Chart.Name .Release.Name -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name .Chart.Name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{- define "any-messages.labels" -}}
app.kubernetes.io/name: {{ .Chart.Name }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" }}
{{- end -}}

{{- define "any-messages.selectorLabels" -}}
app.kubernetes.io/name: {{ .Chart.Name }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "any-messages.usesSqlite" -}}
{{- if eq .Values.database.driver "sqlite" }}true{{ end -}}
{{- end -}}

{{- define "any-messages.validate" -}}
{{- if and (eq .Values.database.driver "postgres") (not .Values.secretEnv.databaseUrl.secretName) -}}
{{- fail "database.driver postgres needs secretEnv.databaseUrl.secretName (a Secret holding the database URL)" -}}
{{- end -}}
{{- if and .Values.ingress.enabled .Values.insecure (not (dig "auth" "oidc" "issuer" "" .Values.config)) -}}
{{- fail "ingress.enabled with insecure: true and no config.auth.oidc.issuer would publish an unauthenticated service" -}}
{{- end -}}
{{- if and (eq .Values.database.driver "sqlite") (gt (int .Values.replicaCount) 1) -}}
{{- fail "database.driver sqlite supports one replica; use postgres for replicaCount > 1" -}}
{{- end -}}
{{- end -}}

{{- define "any-messages.env" -}}
- name: ANY_MESSAGES_DATABASE__DRIVER
  value: {{ .Values.database.driver | quote }}
{{- if eq .Values.database.driver "sqlite" }}
- name: ANY_MESSAGES_DATABASE__URL
  value: {{ .Values.database.sqliteUrl | quote }}
{{- else }}
- name: ANY_MESSAGES_DATABASE__URL
  valueFrom:
    secretKeyRef:
      name: {{ .Values.secretEnv.databaseUrl.secretName }}
      key: {{ .Values.secretEnv.databaseUrl.key }}
{{- end }}
{{- with .Values.extraEnv }}
{{ toYaml . }}
{{- end }}
{{- end -}}

{{- define "any-messages.feedOn" -}}
{{- dig "tenancy" "feed" "url" "" .Values.config -}}
{{- end -}}

{{- define "any-messages.ownServiceAccount" -}}
{{- if or .Values.deliver.enabled (include "any-messages.feedOn" .) -}}true{{- end -}}
{{- end -}}
