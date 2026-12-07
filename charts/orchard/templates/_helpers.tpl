{{/*
Expand the name of the chart.
*/}}
{{- define "orchard.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Create a default fully qualified app name.
*/}}
{{- define "orchard.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{/*
Common labels
*/}}
{{- define "orchard.labels" -}}
helm.sh/chart: {{ include "orchard.name" . }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}

{{/*
API selector labels
*/}}
{{- define "orchard.api.selectorLabels" -}}
app.kubernetes.io/name: {{ include "orchard.name" . }}-api
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{/*
Frontend selector labels
*/}}
{{- define "orchard.frontend.selectorLabels" -}}
app.kubernetes.io/name: {{ include "orchard.name" . }}-frontend
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{/*
Database DSN — when using the bundled PostgreSQL, the password is injected
via the DATABASE_PASSWORD env var so it never appears in a ConfigMap.
*/}}
{{- define "orchard.databaseDSN" -}}
{{- if .Values.externalDatabase.dsn }}
{{- .Values.externalDatabase.dsn }}
{{- else if .Values.postgresql.enabled }}
{{- printf "postgres://%s:$(DATABASE_PASSWORD)@%s-postgresql:5432/%s?sslmode=disable" .Values.postgresql.auth.username (include "orchard.fullname" .) .Values.postgresql.auth.database }}
{{- else }}
{{- print "/data/orchard.db" }}
{{- end }}
{{- end }}

{{/*
PostgreSQL secret name — uses existing secret if set, otherwise the bitnami subchart default.
*/}}
{{- define "orchard.postgresSecretName" -}}
{{- if .Values.postgresql.auth.existingSecret }}
{{- .Values.postgresql.auth.existingSecret }}
{{- else }}
{{- printf "%s-postgresql" (include "orchard.fullname" .) }}
{{- end }}
{{- end }}

{{/*
Secret name for JWT
*/}}
{{- define "orchard.secretName" -}}
{{- if .Values.config.auth.existingSecret }}
{{- .Values.config.auth.existingSecret }}
{{- else }}
{{- include "orchard.fullname" . }}
{{- end }}
{{- end }}
