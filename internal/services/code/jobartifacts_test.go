package code_test

import (
	"testing"
	"time"

	"cobranch.dev/internal/services/code"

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
			wantErr: "/cobranch.yaml: line 7: source can't be /, /workspace or start with /cobranch, which a run's pod holds"},
		{name: "in the run's files", settings: job + "      - source: /cobranch/out\n",
			wantErr: "/cobranch.yaml: line 7: source can't be /, /workspace or start with /cobranch, which a run's pod holds"},
		{name: "where the clouds' files are", settings: job + "      - source: /cobranch-cloud\n",
			wantErr: "/cobranch.yaml: line 7: source can't be /, /workspace or start with /cobranch, which a run's pod holds"},
		{name: "one source in another", settings: job + "      - source: /app\n      - source: /app/dist\n",
			wantErr: "/cobranch.yaml: line 8: /app/dist and /app overlap"},
		{name: "a name that is a path", settings: job + "      - source: /app/dist\n        name: a/b\n",
			wantErr: "/cobranch.yaml: line 8: name must be a file's name of up to 100 letters, digits, dots, dashes and underscores"},
		{name: "a size that is none", settings: job + "      - source: /app/dist\n        size: big\n", wantErr: "/cobranch.yaml: line 8: size must be a size such as 2Gi"},
		{name: "kept three days", settings: job + "      - source: /app/dist\n        retention: 72h\n", repository: defaults,
			jobs: keeps(jobs.Artifact{Name: "dist", Source: "/app/dist", Required: true, Retention: jobs.Duration(72 * time.Hour)})},
		{name: "kept the shortest", settings: job + "      - source: /app/dist\n        retention: 1h\n", repository: defaults,
			jobs: keeps(jobs.Artifact{Name: "dist", Source: "/app/dist", Required: true, Retention: jobs.Duration(time.Hour)})},
		{name: "a retention that is none", settings: job + "      - source: /app/dist\n        retention: 3d\n",
			wantErr: "/cobranch.yaml: line 8: retention must be a duration such as 72h, at least 1h"},
		{name: "a retention too short for its takers", settings: job + "      - source: /app/dist\n        retention: 59m\n",
			wantErr: "/cobranch.yaml: line 8: retention must be a duration such as 72h, at least 1h"},
		{name: "a retention of 0", settings: job + "      - source: /app/dist\n        retention: 0s\n",
			wantErr: "/cobranch.yaml: line 8: retention must be a duration such as 72h, at least 1h"},
		{name: "a flag that is none", settings: job + "      - source: /app/dist\n        required: maybe\n",
			wantErr: "/cobranch.yaml: line 8: required must be true or false"},
		{name: "an unknown key", settings: job + "      - source: /app/dist\n        compress: true\n",
			wantErr: "/cobranch.yaml: line 8: an artifact takes no \"compress\""},
		{name: "one name twice in a job", settings: job + "      - source: /a/dist\n      - source: /b/dist\n",
			wantErr: "/cobranch.yaml: line 8: artifact dist is kept twice, by job ci/build and job ci/build"},
		{name: "one name in two jobs", settings: job + "      - source: /dist\n  z:\n    on: {push: }\n    script: z\n    artifacts: [{source: /dist}]\n",
			wantErr: "/cobranch.yaml: line 11: artifact dist is kept twice, by job ci/build and job z"},
		{name: "a webhook", settings: "jobs:\n  a:\n    on: {push: }\n    webhook: {url: \"https://x.example\", signingSecretID: " + secretID + "}\n" +
			"    artifacts: [{source: /dist}]\n", wantErr: "/cobranch.yaml: line 5: only a pod or a script has artifacts"},
		{name: "an agent", settings: "jobs:\n  a:\n    on: {push: }\n    agent: {name: x}\n    artifacts: [{source: /dist}]\n",
			wantErr: "/cobranch.yaml: line 5: only a pod or a script has artifacts"},
	})
}

func TestParseSettingsTakenArtifacts(t *testing.T) {
	const keeper = "jobs:\n  ci/build:\n    on:\n      push: {}\n    script: make build\n    artifacts:\n      - source: /app/dist\n"
	const taker = keeper + "  e2e:\n    on: {push: }\n    script: make e2e\n    artifacts:\n"
	takes := func(edit func(*jobs.Job), takes ...jobs.TakenArtifact) []jobs.Job {
		e2e := buildJob(func(j *jobs.Job) {
			j.Name, j.Script, j.Takes = "e2e", "make e2e", takes
			if edit != nil {
				edit(j)
			}
		})
		return []jobs.Job{buildJob(func(j *jobs.Job) { j.Artifacts = []jobs.Artifact{{Name: "dist", Source: "/app/dist", Required: true}} }), e2e}
	}
	defaults := jobs.DefaultRepositorySettings
	runParseCases(t, []parseCase{
		{name: "another job's", settings: taker + "      - artifactName: dist\n        target: /in\n", repository: defaults,
			jobs: takes(nil, jobs.TakenArtifact{Name: "dist", Job: "ci/build", Target: "/in", Required: true})},
		{name: "not required, beside one it keeps", repository: defaults,
			settings: taker + "      - artifactName: dist\n        target: /in\n        required: false\n      - source: /out\n",
			jobs: takes(func(j *jobs.Job) { j.Artifacts = []jobs.Artifact{{Name: "out", Source: "/out", Required: true}} },
				jobs.TakenArtifact{Name: "dist", Job: "ci/build", Target: "/in"})},
		{name: "one no job keeps", settings: taker + "      - artifactName: site\n        target: /in\n",
			wantErr: "/cobranch.yaml: line 12: no job keeps artifact site"},
		{name: "its own", settings: keeper + "      - artifactName: dist\n        target: /in\n",
			wantErr: "/cobranch.yaml: line 8: job ci/build keeps artifact dist itself"},
		{name: "without repo.read", settings: taker + "      - artifactName: dist\n        target: /in\n    permissions: [annotations.write]\n",
			wantErr: "/cobranch.yaml: line 12: job e2e needs permission repo.read to take artifacts"},
		{name: "a cycle", settings: taker + "      - artifactName: dist\n        target: /in\n      - source: /out\n" +
			"  z:\n    on: {push: }\n    script: z\n    artifacts: [{artifactName: out, target: /in}, {source: /z}]\n" +
			"  ci/first:\n    on: {push: }\n    script: f\n    artifacts: [{artifactName: z, target: /in}, {source: /first}]\n" +
			"  y:\n    on: {push: }\n    script: y\n    artifacts: [{artifactName: first, target: /a}, {artifactName: y2, target: /b}, {source: /y}]\n" +
			"  y2:\n    on: {push: }\n    script: y\n    artifacts: [{artifactName: y, target: /a}, {source: /y2}]\n",
			wantErr: "/cobranch.yaml: line 26: job y waits for itself, through the artifacts jobs take"},
		{name: "one twice", settings: taker + "      - artifactName: dist\n        target: /a\n      - artifactName: dist\n        target: /b\n",
			wantErr: "/cobranch.yaml: line 14: job e2e takes artifact dist twice"},
		{name: "without a target", settings: taker + "      - artifactName: dist\n",
			wantErr: "/cobranch.yaml: line 12: target must be a directory's absolute path, such as /app/dist"},
		{name: "a target in the run's files", settings: taker + "      - artifactName: dist\n        target: /cobranch\n",
			wantErr: "/cobranch.yaml: line 13: target can't be /, /workspace or start with /cobranch, which a run's pod holds"},
		{name: "a target in a source", settings: taker + "      - source: /out\n      - artifactName: dist\n        target: /out/in\n",
			wantErr: "/cobranch.yaml: line 13: /out/in and /out overlap"},
		{name: "a key of a kept one", settings: taker + "      - artifactName: dist\n        target: /in\n        size: 1Gi\n",
			wantErr: "/cobranch.yaml: line 14: a taken artifact takes no \"size\""},
		{name: "a name that is a path", settings: taker + "      - artifactName: a/b\n        target: /in\n",
			wantErr: "/cobranch.yaml: line 12: artifactName must be the name of an artifact another job keeps"},
		{name: "not a mapping", settings: taker + "      - dist\n", wantErr: "/cobranch.yaml: line 12: an artifact needs source, or artifactName and target"},
	})
}

// An installation's longest retention refuses a file whose job asks for longer, at that artifact's line.
func TestParseSettingsWithinRetention(t *testing.T) {
	const settings = "jobs:\n  ci/build:\n    on:\n      push: {}\n    script: make build\n    artifacts:\n" +
		"      - source: /app/dist\n        retention: 24h\n      - artifactName: tools\n        target: /tools\n" +
		"      - source: /app/report\n        retention: 72h\n  ci/tools:\n    on:\n      push: {}\n    script: make tools\n    artifacts:\n      - source: /tools\n"
	tests := []struct {
		name         string
		maxRetention time.Duration
		wantErr      string
	}{
		{name: "no longest"},
		{name: "the longest itself", maxRetention: 72 * time.Hour},
		{name: "longer than the longest", maxRetention: 48 * time.Hour,
			wantErr: "/cobranch.yaml: line 12: retention 72h0m0s is longer than this installation keeps an artifact, 48h0m0s"},
		{name: "the first that is longer", maxRetention: 2 * time.Hour,
			wantErr: "/cobranch.yaml: line 8: retention 24h0m0s is longer than this installation keeps an artifact, 2h0m0s"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := code.ParseSettingsWithin([]byte(settings), tt.maxRetention)
			if got := errorText(err); got != tt.wantErr {
				t.Errorf("ParseSettingsWithin() error = %q, want %q", got, tt.wantErr)
			}
		})
	}
}

// errorText is err's message, "" without one.
func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
