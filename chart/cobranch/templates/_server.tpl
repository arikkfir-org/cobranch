{{/*
A server of one API: its Deployment, Service and budget. Pass a dict of the root context, the component, which names
the subcommand too, and the server's values; and, for the Git workloads, readsBlobs (true for the one that reads packs),
service (false for one nobody calls), env (more of the container's variables, as YAML), volumes (more emptyDirs: a
name, a mountPath and the emptyDir each) and ports (more of the container's: a name and a containerPort each); and,
for the controller, serviceAccount (a ServiceAccount of its own, whose token it mounts); and, for the MCP server,
client (true for a server that only calls the REST API and the Admin API: it takes no database, no URLs but those env
gives it and none of the servers' settings). Values without replicas leave the count to an autoscaler.
*/}}
{{- define "cobranch.server" -}}
{{- $root := .root }}
{{- $component := dict "root" $root "component" .component }}
{{- $name := printf "%s-%s" (include "cobranch.fullname" $root) .component }}
{{- $values := .values }}
{{- $api := ne .component "auth-server" }}
{{- $readsBlobs := .readsBlobs | default false }}
{{- $client := .client | default false }}
apiVersion: apps/v1
kind: Deployment
metadata:
  name: {{ $name }}
  labels:
    {{- include "cobranch.labels" $component | nindent 4 }}
  annotations:
    # Argo CD rolls the servers out once the migrate Job, a wave before, is done.
    argocd.argoproj.io/sync-wave: "2"
spec:
  {{- if hasKey $values "replicas" }}
  replicas: {{ $values.replicas }}
  {{- end }}
  progressDeadlineSeconds: {{ include "cobranch.progressDeadlineSeconds" $root }}
  selector:
    matchLabels:
      {{- include "cobranch.selectorLabels" $component | nindent 6 }}
  # A new pod turns ready, its schema migrated, before an old one stops.
  strategy:
    type: RollingUpdate
    rollingUpdate:
      maxSurge: 1
      maxUnavailable: 0
  template:
    metadata:
      labels:
        {{- include "cobranch.labels" $component | nindent 8 }}
      {{- with $values.podAnnotations }}
      annotations:
        {{- toYaml . | nindent 8 }}
      {{- end }}
    spec:
      {{- if .serviceAccount }}
      serviceAccountName: {{ .serviceAccount }}
      automountServiceAccountToken: true
      {{- else }}
      {{- if $readsBlobs }}
      serviceAccountName: {{ include "cobranch.serviceAccount" $root }}
      {{- end }}
      automountServiceAccountToken: false
      {{- end }}
      {{- with $root.Values.imagePullSecrets }}
      imagePullSecrets:
        {{- toYaml . | nindent 8 }}
      {{- end }}
      {{- include "cobranch.podSecurityContext" . | nindent 6 }}
      {{- include "cobranch.spread" $component | nindent 6 }}
      {{- include "cobranch.placement" $values | nindent 6 }}
      containers:
        - name: {{ .component }}
          image: {{ include "cobranch.image" (dict "root" $root "image" $root.Values.images.cobranch) }}
          imagePullPolicy: {{ $root.Values.images.cobranch.pullPolicy }}
          args: [{{ .component }}]
          ports:
            - name: http
              containerPort: 8080
            {{- range .ports }}
            - name: {{ .name }}
              containerPort: {{ .containerPort }}
            {{- end }}
            {{- $metrics := $root.Values.telemetry.metrics | default dict }}
            {{- if eq ($metrics.exporter | default "") "prometheus" }}
            - name: metrics
              containerPort: {{ $metrics.port }}
            {{- end }}
          env:
            - name: COBRANCH_HTTP_ADDR
              value: ":8080"
            {{- if $client }}
            {{- else if $api }}
            {{- if $readsBlobs }}
            - name: COBRANCH_BLOB_URL
              value: {{ $root.Values.blob.url | quote }}
            {{- with $root.Values.blob.moveFromURL }}
            - name: COBRANCH_BLOB_MOVE_FROM_URL
              value: {{ . | quote }}
            {{- end }}
            {{- end }}
            {{- if not (has .component (list "push-worker" "mirror-worker")) }}
            {{- with include "cobranch.limitsEnv" $root | trim }}
            {{- . | nindent 12 }}
            {{- end }}
            {{- end }}
            {{- if eq .component "admin-server" }}
            {{- with include "cobranch.signUpEnv" $root | trim }}
            {{- . | nindent 12 }}
            {{- end }}
            {{- include "cobranch.providersEnv" $root | nindent 12 }}
            {{- include "cobranch.secretsKeyEnv" $root | nindent 12 }}
            {{- with include "cobranch.modelCatalogEnv" $root | trim }}
            {{- . | nindent 12 }}
            {{- end }}
            {{- else if has .component (list "rest-server" "graphql-server" "git-server" "controller" "mirror-worker") }}
            {{- include "cobranch.secretsKeyEnv" $root | nindent 12 }}
            {{- end }}
            {{- if has .component (list "rest-server" "graphql-server") }}
            {{- include "cobranch.visitorsEnv" $root | nindent 12 }}
            {{- end }}
            {{- else }}
            {{- include "cobranch.authEnv" $root | nindent 12 }}
            {{- end }}
            {{- if not $client }}
            {{- include "cobranch.urlsEnv" $root | nindent 12 }}
            {{- end }}
            {{- include "cobranch.telemetryEnv" $root | nindent 12 }}
            {{- if not $client }}
            {{- include "cobranch.databaseEnv" $root | nindent 12 }}
            {{- end }}
            {{- with .env }}
            {{- . | nindent 12 }}
            {{- end }}
          {{- with $root.Values.blob.envFromSecret }}
          {{- if $readsBlobs }}
          envFrom:
            - secretRef:
                name: {{ . }}
          {{- end }}
          {{- end }}
          # Only the process: a database outage makes the pods unready, never restarts them.
          livenessProbe:
            httpGet:
              path: /healthz
              port: http
            periodSeconds: 10
          # The schema is at least this version's, and the database (and the object store, for the Git server) answer.
          readinessProbe:
            httpGet:
              path: /readyz
              port: http
            periodSeconds: 5
            timeoutSeconds: 3
          resources:
            {{- toYaml $values.resources | nindent 12 }}
          securityContext:
            {{- include "cobranch.containerSecurityContext" . | nindent 12 }}
          volumeMounts:
            - name: tmp
              mountPath: /tmp
            {{- if and $readsBlobs $root.Values.blob.volume }}
            - name: blob
              mountPath: {{ $root.Values.blob.mountPath }}
            {{- end }}
            {{- range .volumes }}
            - name: {{ .name }}
              mountPath: {{ .mountPath }}
            {{- end }}
      volumes:
        - name: tmp
          emptyDir: {}
        {{- if $readsBlobs }}
        {{- with $root.Values.blob.volume }}
        - {{- toYaml (merge (dict "name" "blob") .) | nindent 10 }}
        {{- end }}
        {{- end }}
        {{- range .volumes }}
        - name: {{ .name }}
          emptyDir:
            {{- toYaml .emptyDir | nindent 12 }}
        {{- end }}
{{- if (hasKey . "service" | ternary .service true) }}
---
apiVersion: v1
kind: Service
metadata:
  name: {{ $name }}
  labels:
    {{- include "cobranch.labels" $component | nindent 4 }}
spec:
  selector:
    {{- include "cobranch.selectorLabels" $component | nindent 4 }}
  ports:
    - name: http
      port: 80
      targetPort: http
{{- end }}
---
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata:
  name: {{ $name }}
  labels:
    {{- include "cobranch.labels" $component | nindent 4 }}
spec:
  maxUnavailable: 1
  # A drain may evict an unready pod: with one replica, the budget would hold the drain otherwise.
  unhealthyPodEvictionPolicy: AlwaysAllow
  selector:
    matchLabels:
      {{- include "cobranch.selectorLabels" $component | nindent 6 }}
{{- end -}}
