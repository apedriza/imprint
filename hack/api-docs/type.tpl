{{- define "type" -}}
{{- $type := . -}}
{{- if markdownShouldRenderType $type }}
## {{ $type.Name }}

{{ $type.Doc }}
{{ if $type.References }}
Used in: {{ range $i, $ref := $type.SortedReferences }}{{ if $i }}, {{ end }}{{ markdownRenderTypeLink $ref }}{{ end }}.
{{ end }}
{{- if $type.Validation }}
Validation:
{{ range $type.Validation }}
- {{ markdownRenderFieldDoc . }}
{{- end }}
{{ end }}
{{- if $type.Members }}
| Field | Description | Default | Validation |
|---|---|---|---|
{{ range $type.Members -}}
| `{{ .Name }}`<br>{{ markdownRenderType .Type }} | {{ if eq .Name "metadata" }}Standard Kubernetes metadata.{{ else }}{{ markdownRenderFieldDoc .Doc }}{{ end }} | {{ markdownRenderDefault .Default }} | {{ range $i, $v := .Validation }}{{ if $i }}<br>{{ end }}{{ markdownRenderFieldDoc $v }}{{ end }} |
{{ end }}
{{- end }}
{{- if $type.EnumValues }}
| Value | Description |
|---|---|
{{ range $type.EnumValues -}}
| `{{ .Name }}` | {{ markdownRenderFieldDoc .Doc }} |
{{ end }}
{{- end }}
{{- end }}
{{- end -}}
