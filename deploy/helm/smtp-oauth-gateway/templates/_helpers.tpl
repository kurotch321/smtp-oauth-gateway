{{/* Expand the name of the chart. */}}
{{- define "sog.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* Create a fully qualified app name. */}}
{{- define "sog.fullname" -}}
{{- if .Values.fullnameOverride -}}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- $name := default .Chart.Name .Values.nameOverride -}}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{- define "sog.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "sog.labels" -}}
helm.sh/chart: {{ include "sog.chart" . }}
{{ include "sog.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{- define "sog.selectorLabels" -}}
app.kubernetes.io/name: {{ include "sog.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "sog.secretName" -}}
{{ include "sog.fullname" . }}-env
{{- end -}}

{{- define "sog.tlsSecretName" -}}
{{- if .Values.smtp.tls.certManager.enabled -}}
{{- .Values.smtp.tls.certManager.secretName -}}
{{- else -}}
{{- .Values.smtp.tls.existingSecret -}}
{{- end -}}
{{- end -}}
