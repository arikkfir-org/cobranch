package code_test

import (
	"testing"

	"cobranch.dev/internal/services/jobs"
)

func TestParseSettingsCloud(t *testing.T) {
	const job = "jobs:\n  ci/build:\n    on:\n      push: {}\n    script: make build\n    cloud:\n"
	const provider = "projects/123456/locations/global/workloadIdentityPools/my-pool/providers/cobranch"
	const providerForm = "provider must be projects/<number>/locations/global/workloadIdentityPools/<pool>/providers/<provider>"
	signsIn := func(g jobs.GoogleCloud) []jobs.Job {
		return []jobs.Job{buildJob(func(j *jobs.Job) { j.Cloud = &jobs.Cloud{Google: &g} })}
	}
	defaults := jobs.DefaultRepositorySettings
	runParseCases(t, []parseCase{
		{name: "a provider", settings: job + "      google:\n        provider: " + provider + "\n", repository: defaults,
			jobs: signsIn(jobs.GoogleCloud{Provider: provider})},
		{name: "a provider and a service account", repository: defaults,
			settings: job + "      google:\n        provider: " + provider + "\n        serviceAccount: reader@my-project.iam.gserviceaccount.com\n",
			jobs:     signsIn(jobs.GoogleCloud{Provider: provider, ServiceAccount: "reader@my-project.iam.gserviceaccount.com"})},
		{name: "none", settings: job[:len(job)-1] + " ~\n", repository: defaults, jobs: []jobs.Job{buildJob(nil)}},
		{name: "not a mapping", settings: job[:len(job)-1] + " google\n", wantErr: "/cobranch.yaml: line 6: cloud must name a cloud: only google is supported"},
		{name: "no cloud", settings: job[:len(job)-1] + " {}\n", wantErr: "/cobranch.yaml: line 6: cloud must name a cloud: only google is supported"},
		{name: "another cloud", settings: job + "      aws:\n        role: x\n", wantErr: "/cobranch.yaml: line 7: cloud aws isn't supported: only google is supported"},
		{name: "another cloud beside google", settings: job + "      google:\n        provider: " + provider + "\n      azure: {}\n",
			wantErr: "/cobranch.yaml: line 9: cloud azure isn't supported: only google is supported"},
		{name: "google twice", settings: job + "      google:\n        provider: " + provider + "\n      google: {}\n",
			wantErr: "/cobranch.yaml: line 9: cloud names \"google\" twice"},
		{name: "without a provider", settings: job + "      google:\n        serviceAccount: reader@my-project.iam.gserviceaccount.com\n",
			wantErr: "/cobranch.yaml: line 8: google needs a provider: " + providerForm},
		{name: "a provider by its project's ID", settings: job + "      google:\n        provider: " +
			"projects/my-project/locations/global/workloadIdentityPools/my-pool/providers/cobranch\n", wantErr: "/cobranch.yaml: line 8: " + providerForm},
		{name: "a provider as its audience", settings: job + "      google:\n        provider: //iam.googleapis.com/" + provider + "\n",
			wantErr: "/cobranch.yaml: line 8: " + providerForm},
		{name: "a provider that is a list", settings: job + "      google:\n        provider: [a]\n", wantErr: "/cobranch.yaml: line 8: " + providerForm},
		{name: "a service account that is no email", settings: job + "      google:\n        provider: " + provider + "\n        serviceAccount: reader\n",
			wantErr: "/cobranch.yaml: line 9: serviceAccount must be a service account's email, such as reader@my-project.iam.gserviceaccount.com"},
		{name: "an unknown key", settings: job + "      google:\n        provider: " + provider + "\n        project: my-project\n",
			wantErr: "/cobranch.yaml: line 9: cloud.google takes no \"project\""},
		{name: "a webhook", settings: "jobs:\n  a:\n    on: {push: }\n    webhook: {url: \"https://x.example\", signingSecretID: " + secretID + "}\n" +
			"    cloud: {google: {provider: " + provider + "}}\n", wantErr: "/cobranch.yaml: line 5: only a pod or a script signs in to a cloud"},
		{name: "an agent", settings: "jobs:\n  a:\n    on: {push: }\n    agent: {name: x}\n    cloud: {google: {provider: " + provider + "}}\n",
			wantErr: "/cobranch.yaml: line 5: only a pod or a script signs in to a cloud"},
	})
}
