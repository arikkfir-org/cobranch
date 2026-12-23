#!/bin/sh
# Lints chart/cobranch with its defaults, packs in the database included, and validates what it renders: with the
# bundled database, packs in a Google Cloud Storage bucket, moved there from the database, which maintenance deletes
# from, backups to another, a host per workload,
# SSH behind a load balancer, Google,
# traces and metrics for Prometheus, and with an external database, packs moving from the
# database into an S3 bucket, a migration and rollouts that may take 20 minutes,
# one host with a path per workload, SSH with the operator's host key, another provider, an autoscaled push worker, no
# traces, its own limits, the demo data with its seed Job, job pods placed, bounded by a quota and held by the
# cluster's own policies, reaching the operator's gateway, agents in an image of their own, pulled with a pull secret, and a repository listed to
# deliver into the cluster, its namespaces enforcing a Pod Security level of the operator's. Writes the bundled
# PostgreSQL's image to .ci/postgresql-image, for the cluster to load.
set -eu
chart=chart/cobranch
out=.ci/manifests
mkdir -p "$out"
helm lint --strict "$chart"
helm template cobranch "$chart" --namespace cobranch --set blob.url=gs://cobranch-objects --set backup.url=gs://cobranch-backups \
  --set blob.retired.url=postgres:// --set blob.retired.deletes=unreferenced \
  --set urls.console=https://cobranch.example.com --set urls.rest=https://api.cobranch.example.com \
  --set urls.graphql=https://graphql.cobranch.example.com --set urls.auth=https://auth.cobranch.example.com \
  --set urls.admin=https://admin-api.cobranch.example.com --set urls.backOffice=https://admin.cobranch.example.com \
  --set urls.git=https://git.cobranch.example.com --set urls.mcp=https://mcp.cobranch.example.com --set urls.gitSSH=ssh://git@git.cobranch.example.com \
  --set gitServer.ssh.service.type=LoadBalancer --set gitServer.ssh.service.loadBalancerClass=networking.gke.io/l4-regional-external \
  --set 'auth.providers[0].id=google' --set 'auth.providers[0].name=Google' --set 'auth.providers[0].preset=google' \
  --set 'auth.providers[0].clientID=1234.apps.googleusercontent.com' \
  --set 'auth.providers[0].clientSecret.secretName=cobranch-google' --set 'auth.admins[0]=alice@example.com' \
  --set httpRoute.enabled=true --set 'httpRoute.parentRefs[0].name=gateway' \
  --set telemetry.traces.endpoint=http://otel-collector.observability:4318 --set telemetry.traces.headersSecret=otlp \
  --set-json telemetry.traces.sampleRatio=0.25 --set telemetry.env.OTEL_RESOURCE_ATTRIBUTES=deployment.environment.name=ci \
  --set telemetry.metrics.exporter=prometheus \
  >"$out/routes.yaml"
helm template cobranch "$chart" --namespace cobranch --set blob.url=s3://cobranch-objects --set blob.moveFromURL=postgres:// \
  --set postgresql.enabled=false --set externalDatabase.existingSecret=cobranch-database \
  --set urls.console=https://cobranch.example.com --set urls.rest=https://cobranch.example.com/api \
  --set urls.graphql=https://cobranch.example.com/graphql --set urls.auth=https://cobranch.example.com/auth \
  --set urls.admin=https://cobranch.example.com/admin --set urls.backOffice=https://cobranch.example.com/back-office \
  --set urls.git=https://cobranch.example.com/git --set urls.mcp=https://cobranch.example.com/mcp --set pushWorker.replicas=null \
  --set urls.gitSSH=ssh://git@cobranch.example.com:2222 --set gitServer.ssh.service.port=2222 \
  --set gitServer.ssh.hostKey.existingSecret=cobranch-ssh-host-key \
  --set 'auth.providers[0].id=my-idp' --set 'auth.providers[0].issuer=https://idp.example.com' \
  --set 'auth.providers[0].clientID=cobranch' --set 'auth.providers[0].clientSecret.secretName=cobranch-idp' \
  --set 'auth.providers[0].clientSecret.key=secret' --set auth.signUpPolicy=domains --set 'auth.signUpDomains[0]=example.com' \
  --set organizations.selfServe=false --set limits.organizationsPerUser=0 --set limits.repositoriesPerOrganization=500 \
  --set limits.gitDataPerOrganization=20Gi --set limits.runArtifactsPerOrganization=20Gi --set limits.runArtifactsTotal=0 \
  --set seed.enabled=true --set migrate.activeDeadlineSeconds=1200 \
  --set jobs.admissionPoliciesEnabled=false --set jobs.quota.pods=10 --set-string 'jobs.namespaceLabels.example\.com/jobs=true' \
  --set jobs.nodeSelector.pool=jobs --set-json 'jobs.tolerations=[{"key":"pool","value":"jobs","effect":"NoSchedule"}]' \
  --set-json 'jobs.egress.dns=[{"namespaceSelector":{},"podSelector":{"matchLabels":{"k8s-app":"kube-dns"}}}]' \
  --set-json 'jobs.egress.gateway=[{"to":[{"namespaceSelector":{"matchLabels":{"kubernetes.io/metadata.name":"ingress"}},"podSelector":{"matchLabels":{"app.kubernetes.io/name":"traefik"}}}],"ports":[{"protocol":"TCP","port":8443}]}]' \
  --set agents.image=registry.example.com/agents:1.0 --set-json 'agents.resources={"requests":{"cpu":"1","memory":"2Gi"}}' \
  --set agents.maxTurns=100 --set 'imagePullSecrets[0].name=registry' \
  --set-json 'delivery.inCluster.repositories=[{"id":"0193a8c2-5c1e-7f20-9d4b-3e1f6a2b7c90"}]' --set delivery.inCluster.podSecurity=baseline \
  --set httpRoute.enabled=true --set 'httpRoute.parentRefs[0].name=gateway' >"$out/external.yaml"
kubeconform -strict -summary -kubernetes-version 1.37.0 -schema-location default \
  -schema-location 'https://raw.githubusercontent.com/datreeio/CRDs-catalog/main/{{.Group}}/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json' \
  "$out"/*.yaml
yq '.postgresql.image.repository + ":" + .postgresql.image.tag' "$chart/values.yaml" >.ci/postgresql-image
