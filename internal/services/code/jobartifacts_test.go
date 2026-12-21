package code_test

import (
	"testing"

	"cobranch.dev/internal/services/jobs"
)

func TestParseSettingsArtifacts(t *testing.T) {
	const job = "jobs:\n  ci/build:\n    on:\n      push: {}\n    script: make build\n    artifacts:\n"
	keeps := func(artifacts ...jobs.Artifact) []jobs.Job {
		return []jobs.Job{buildJob(func(j *jobs.Job) { j.Artifacts = artifacts })}
	}
	defaults := jobs.DefaultRepositorySettings
	runParseCases(t, []parseCase{
		{name: "a directory, by its last part", settings: job + "      - source: /app/dist\n", repository: defaults,
			jobs: keeps(jobs.Artifact{Name: "dist", Source: "/app/dist", Required: true})},
		{name: "every setting", repository: defaults,
			settings: job + "      - source: /app/dist\n        name: site\n        size: 2Gi\n        saveOnFailures: true\n        required: false\n",
			jobs:     keeps(jobs.Artifact{Name: "site", Source: "/app/dist", Size: 2 << 30, SaveOnFailures: true})},
		{name: "two, one in the workspace", settings: job + "      - source: /workspace/dist\n      - source: /report\n", repository: defaults,
			jobs: keeps(jobs.Artifact{Name: "dist", Source: "/workspace/dist", Required: true}, jobs.Artifact{Name: "report", Source: "/report", Required: true})},
		{name: "not a list", settings: job[:len(job)-1] + " {source: /a}\n", wantErr: "/cobranch.yaml: line 6: artifacts must be a list"},
		{name: "without a source", settings: job + "      - name: dist\n", wantErr: "/cobranch.yaml: line 7: source must be a directory's absolute path, such as /app/dist"},
		{name: "a relative source", settings: job + "      - source: dist\n", wantErr: "/cobranch.yaml: line 7: source must be a directory's absolute path, such as /app/dist"},
		{name: "a source that isn't clean", settings: job + "      - source: /app/../dist\n",
			wantErr: "/cobranch.yaml: line 7: source must be a directory's absolute path, such as /app/dist"},
		{name: "the workspace itself", settings: job + "      - source: /workspace\n",
			wantErr: "/cobranch.yaml: line 7: source can't be /, /workspace or in /cobranch, which every run's pod holds"},
		{name: "in the run's files", settings: job + "      - source: /cobranch/out\n",
			wantErr: "/cobranch.yaml: line 7: source can't be /, /workspace or in /cobranch, which every run's pod holds"},
		{name: "one source in another", settings: job + "      - source: /app\n      - source: /app/dist\n",
			wantErr: "/cobranch.yaml: line 8: source /app/dist and source /app overlap"},
		{name: "a name that is a path", settings: job + "      - source: /app/dist\n        name: a/b\n",
			wantErr: "/cobranch.yaml: line 8: name must be a file's name of up to 100 letters, digits, dots, dashes and underscores"},
		{name: "a size that is none", settings: job + "      - source: /app/dist\n        size: big\n", wantErr: "/cobranch.yaml: line 8: size must be a size such as 2Gi"},
		{name: "a flag that is none", settings: job + "      - source: /app/dist\n        required: maybe\n",
			wantErr: "/cobranch.yaml: line 8: required must be true or false"},
		{name: "an unknown key", settings: job + "      - source: /app/dist\n        compress: true\n",
			wantErr: "/cobranch.yaml: line 8: an artifact takes no \"compress\""},
		{name: "taking one", settings: job + "      - artifactName: dist\n        target: /app/dist\n",
			wantErr: "/cobranch.yaml: line 7: taking an artifact is not available yet"},
		{name: "one name twice in a job", settings: job + "      - source: /a/dist\n      - source: /b/dist\n",
			wantErr: "/cobranch.yaml: line 8: artifact dist is kept twice, by job ci/build and job ci/build"},
		{name: "one name in two jobs", settings: job + "      - source: /dist\n  z:\n    on: {push: }\n    script: z\n    artifacts: [{source: /dist}]\n",
			wantErr: "/cobranch.yaml: line 11: artifact dist is kept twice, by job ci/build and job z"},
		{name: "a webhook", settings: "jobs:\n  a:\n    on: {push: }\n    webhook: {url: \"https://x.example\", signingSecretID: " + secretID + "}\n" +
			"    artifacts: [{source: /dist}]\n", wantErr: "/cobranch.yaml: line 5: only a pod or a script keeps artifacts"},
		{name: "an agent", settings: "jobs:\n  a:\n    on: {push: }\n    agent: {name: x}\n    artifacts: [{source: /dist}]\n",
			wantErr: "/cobranch.yaml: line 5: only a pod or a script keeps artifacts"},
	})
}
