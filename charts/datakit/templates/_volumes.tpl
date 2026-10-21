{{/* The chart-owned lists are shared by rendering and extra-volume validation. */}}
{{- define "datakit.volumes" -}}
{{- $isAutopilotCloud := .Values.gkeAutopilot.enabled -}}
{{- $isAutopilotPartner := (.Values.gkeAutopilotPartner | default dict).enabled | default false -}}
{{- if $isAutopilotPartner }}
- hostPath:
    path: /var/run/containerd
    type: Directory
  name: containerd
- hostPath:
    path: /proc
    type: Directory
  name: proc
- hostPath:
    path: /var/log/pods
    type: Directory
  name: pod-logs
- emptyDir: {}
  name: cache
{{- else if $isAutopilotCloud }}
- emptyDir: {}
  name: cache
{{- else }}
- hostPath:
    path: /var/run
  name: run
- hostPath:
    path: /
  name: rootfs
- hostPath:
    path: {{ .Values.datakit.cache.mountPath }}
  name: cache
- hostPath:
    path: /sys/kernel/debug
  name: debugfs
{{- end }}
{{- if .Values.iploc.enable }}
- emptyDir: {}
  name: datakit-ipdb
{{- end }}
{{- if and .Values.git_repos.enable (ne .Values.git_repos.git_key_path "-") }}
- configMap:
    name: id-rsa
  name: id-rsa
{{- end }}
{{- if .Values.dkconfig }}
- configMap:
    name: datakit-conf
  name: datakit-conf
{{- end }}
{{- end -}}

{{- define "datakit.volumeMounts" -}}
{{- $isAutopilotCloud := .Values.gkeAutopilot.enabled -}}
{{- $isAutopilotPartner := (.Values.gkeAutopilotPartner | default dict).enabled | default false -}}
{{- if $isAutopilotPartner }}
- mountPath: /var/run/containerd
  name: containerd
  readOnly: true
- mountPath: /rootfs/proc
  name: proc
  readOnly: true
- mountPath: /rootfs/var/log/pods
  name: pod-logs
  readOnly: true
- mountPath: /usr/local/datakit/cache
  name: cache
  readOnly: false
{{- else if $isAutopilotCloud }}
- mountPath: /usr/local/datakit/cache
  name: cache
  readOnly: false
{{- else }}
- mountPath: /var/run
  name: run
- mountPath: /rootfs
  name: rootfs
- mountPath: /sys/kernel/debug
  name: debugfs
- mountPath: /usr/local/datakit/cache
  name: cache
  readOnly: false
{{- end }}
{{- if .Values.iploc.enable }}
- mountPath: /usr/local/datakit/data/ipdb/iploc/
  name: datakit-ipdb
{{- end }}
{{- if and .Values.git_repos.enable (ne .Values.git_repos.git_key_path "-") }}
- mountPath: /usr/local/datakit/id_rsa
  name: id-rsa
  subPath: id_rsa
{{- end }}
{{- if .Values.dkconfig }}
{{- range .Values.dkconfig }}
{{- with . }}
- mountPath: {{ .path }}
  name: datakit-conf
  subPath: {{ .name }}
{{- end }}
{{- end }}
{{- end }}
{{- end -}}

{{/* Validate only additions so existing configurations retain their behavior. */}}
{{- define "datakit.extendVolumeList" -}}
{{- $seen := dict -}}
{{- range .base -}}
{{- $_ := set $seen (index . $.key) true -}}
{{- end -}}
{{- range $index, $entry := .extra -}}
{{- $value := index $entry $.key -}}
{{- if hasKey $seen $value -}}
{{- fail (printf "%s[%d].%s %q conflicts with an existing entry" $.option $index $.key $value) -}}
{{- end -}}
{{- $_ := set $seen $value true -}}
{{- end -}}
{{- toYaml (concat .base (.extra | default list)) -}}
{{- end -}}
