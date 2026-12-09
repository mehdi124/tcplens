{{/* Chart name, truncated to 63 characters. */}}
{{- define "tcplens.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/* Full name: release name plus chart name, unless the release name already contains it. */}}
{{- define "tcplens.fullname" -}}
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

{{- define "tcplens.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/* Labels on every resource. */}}
{{- define "tcplens.labels" -}}
helm.sh/chart: {{ include "tcplens.chart" . }}
{{ include "tcplens.selectorLabels" . }}
app.kubernetes.io/version: {{ .Values.image.tag | default .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/part-of: tcplens
{{- end }}

{{/* Labels that select the agent pods. */}}
{{- define "tcplens.selectorLabels" -}}
app.kubernetes.io/name: {{ include "tcplens.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{- define "tcplens.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "tcplens.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{- define "tcplens.image" -}}
{{- printf "%s:%s" .Values.image.repository (.Values.image.tag | default (printf "v%s" .Chart.AppVersion)) }}
{{- end }}

{{/* Whether the XDP filter is enabled. */}}
{{- define "tcplens.xdp" -}}
{{- if .Values.xdp.interfaces }}true{{ end -}}
{{- end }}

{{/* Whether the XDP filter has a rules file. */}}
{{- define "tcplens.xdpRules" -}}
{{- if or .Values.xdp.rules .Values.xdp.existingConfigMap }}true{{ end -}}
{{- end }}

{{/* ConfigMap with the XDP rules. */}}
{{- define "tcplens.xdpConfigMap" -}}
{{- .Values.xdp.existingConfigMap | default (printf "%s-xdp" (include "tcplens.fullname" .)) -}}
{{- end }}
