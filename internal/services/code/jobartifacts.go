package code

import (
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/system/config"
)

// parseArtifacts reads a job's artifacts: the directories its runs keep, each with a name of its own, and those of
// other jobs its runs take.
func parseArtifacts(job *jobs.Job, node *yaml.Node) error {
	if node == nil || isNull(node) {
		return nil
	}
	if node.Kind != yaml.SequenceNode {
		return &SettingsError{Line: node.Line, Message: "artifacts must be a list"}
	}
	if kind := job.Kind(); kind == jobs.KindWebhook || kind == jobs.KindAgent {
		return &SettingsError{Line: node.Line, Message: "only a pod or a script has artifacts"}
	}
	var dirs []string
	for _, item := range node.Content {
		if item.Kind != yaml.MappingNode {
			return &SettingsError{Line: item.Line, Message: "an artifact needs source, or artifactName and target"}
		}
		dir, err := parseArtifact(job, item)
		if err != nil {
			return err
		}
		for _, other := range dirs {
			if within(dir, other) || within(other, dir) {
				return &SettingsError{Line: item.Line, Message: fmt.Sprintf("%s and %s overlap", dir, other)}
			}
		}
		dirs = append(dirs, dir)
	}
	return nil
}

// parseArtifact reads one artifact into job, kept (source) or taken (artifactName), and answers its directory.
func parseArtifact(job *jobs.Job, node *yaml.Node) (string, error) {
	if valueOf(node, "artifactName") != nil {
		t, err := parseTakenArtifact(node)
		job.Takes = append(job.Takes, t)
		return t.Target, err
	}
	a, err := parseKeptArtifact(node)
	job.Artifacts = append(job.Artifacts, a)
	return a.Source, err
}

// artifactDir reads the directory an artifact's key names: an absolute path that hides nothing every run's pod holds.
func artifactDir(node *yaml.Node, key string) (string, error) {
	n := valueOf(node, key)
	if n == nil || n.Kind != yaml.ScalarNode || !path.IsAbs(n.Value) || path.Clean(n.Value) != n.Value {
		return "", &SettingsError{Line: node.Line, Message: key + " must be a directory's absolute path, such as /app/dist"}
	}
	// A volume there would hide what a run's pod holds: every directory of Cobranch's starts /cobranch.
	if n.Value == "/" || n.Value == "/workspace" || strings.HasPrefix(n.Value, "/cobranch") {
		return "", &SettingsError{Line: n.Line, Message: key + " can't be /, /workspace or start with /cobranch, which a run's pod holds"}
	}
	return n.Value, nil
}

// artifactFlag reads a true or false key of an artifact into into, which keeps its value without the key.
func artifactFlag(node *yaml.Node, key string, into *bool) error {
	if n := valueOf(node, key); n != nil && (n.Kind != yaml.ScalarNode || n.Tag != "!!bool" || n.Decode(into) != nil) {
		return &SettingsError{Line: n.Line, Message: key + " must be true or false"}
	}
	return nil
}

// parseTakenArtifact reads an artifact a job takes of another job. resolveTakes finds that job.
func parseTakenArtifact(node *yaml.Node) (jobs.TakenArtifact, error) {
	t := jobs.TakenArtifact{Required: true}
	if err := onlyKeys(node, "a taken artifact", "artifactName", "target", "required"); err != nil {
		return t, err
	}
	n := valueOf(node, "artifactName")
	if n.Kind != yaml.ScalarNode || !artifactName.MatchString(n.Value) {
		return t, &SettingsError{Line: n.Line, Message: "artifactName must be the name of an artifact another job keeps"}
	}
	t.Name = n.Value
	var err error
	if t.Target, err = artifactDir(node, "target"); err != nil {
		return t, err
	}
	return t, artifactFlag(node, "required", &t.Required)
}

// parseKeptArtifact reads one artifact a job keeps.
func parseKeptArtifact(node *yaml.Node) (jobs.Artifact, error) {
	a := jobs.Artifact{Required: true}
	if err := onlyKeys(node, "an artifact", "source", "name", "size", "saveOnFailures", "retention", "required"); err != nil {
		return a, err
	}
	var err error
	if a.Source, err = artifactDir(node, "source"); err != nil {
		return a, err
	}
	a.Name = path.Base(a.Source)
	named := valueOf(node, "source")
	if n := valueOf(node, "name"); n != nil {
		a.Name, named = n.Value, n
	}
	if !artifactName.MatchString(a.Name) {
		return a, &SettingsError{Line: named.Line, Message: "name must be a file's name of up to 100 letters, digits, dots, dashes and underscores"}
	}
	if n := valueOf(node, "size"); n != nil {
		var size config.Size
		if n.Kind != yaml.ScalarNode || size.Decode(n.Value) != nil {
			return a, &SettingsError{Line: n.Line, Message: "size must be a size such as 2Gi"}
		}
		a.Size = int64(size)
	}
	if err := artifactFlag(node, "saveOnFailures", &a.SaveOnFailures); err != nil {
		return a, err
	}
	if n := valueOf(node, "retention"); n != nil {
		d, err := time.ParseDuration(n.Value)
		if n.Kind != yaml.ScalarNode || err != nil || d < jobs.MinArtifactRetention {
			return a, &SettingsError{Line: n.Line, Message: "retention must be a duration such as 72h, at least 1h"}
		}
		a.Retention = jobs.Duration(d)
	}
	return a, artifactFlag(node, "required", &a.Required)
}

// within reports whether dir is parent or inside it.
func within(dir, parent string) bool {
	return dir == parent || strings.HasPrefix(dir, strings.TrimSuffix(parent, "/")+"/")
}

// retentionsWithin refuses an artifact kept longer than maxRetention, the installation's longest: none when 0. node is
// the jobs, whose artifacts are all's, in the file's order.
func retentionsWithin(node *yaml.Node, all []jobs.Job, maxRetention time.Duration) error {
	for _, job := range all {
		for i, a := range job.Artifacts {
			if maxRetention > 0 && time.Duration(a.Retention) > maxRetention {
				return &SettingsError{Line: valueOf(artifactItems(node, job.Name, "source")[i], "retention").Line,
					Message: fmt.Sprintf("retention %s is longer than this installation keeps an artifact, %s", time.Duration(a.Retention), maxRetention)}
			}
		}
	}
	return nil
}

// uniqueArtifacts refuses two of the file's jobs keeping an artifact of one name: a taker names it alone. node is the
// jobs, whose artifacts are all's, in the file's order.
func uniqueArtifacts(node *yaml.Node, all []jobs.Job) error {
	kept := map[string][]jobs.Artifact{}
	for _, job := range all {
		kept[job.Name] = job.Artifacts
	}
	keeper := map[string]string{}
	for i := 0; i+1 < len(node.Content); i += 2 {
		job := node.Content[i].Value
		items := artifactItems(node, job, "source")
		for j, a := range kept[job] {
			if other, taken := keeper[a.Name]; taken {
				return &SettingsError{Line: items[j].Line, Message: fmt.Sprintf("artifact %s is kept twice, by job %s and job %s", a.Name, other, job)}
			}
			keeper[a.Name] = job
		}
	}
	return nil
}

// artifactItems are the items of a job's artifacts that have key, in the file's jobs: source for those it keeps,
// artifactName for those it takes.
func artifactItems(node *yaml.Node, job, key string) []*yaml.Node {
	var out []*yaml.Node
	if items := valueOf(valueOf(node, job), "artifacts"); items != nil {
		for _, item := range items.Content {
			if valueOf(item, key) != nil {
				out = append(out, item)
			}
		}
	}
	return out
}

// resolveTakes names, in each job that takes an artifact, the job that keeps it, and refuses a taker that could never
// start: one that takes an artifact no other job keeps, may not read the repository, or waits, through what jobs take,
// for itself.
func resolveTakes(node *yaml.Node, all []jobs.Job) error {
	keeper, takesFrom := map[string]string{}, map[string][]string{}
	for _, job := range all {
		for _, a := range job.Artifacts {
			keeper[a.Name] = job.Name
		}
	}
	for i, job := range all {
		for j, t := range job.Takes {
			line := takeLine(node, job.Name, j)
			switch from, kept := keeper[t.Name]; {
			case !kept:
				return &SettingsError{Line: line, Message: fmt.Sprintf("no job keeps artifact %s", t.Name)}
			case from == job.Name:
				return &SettingsError{Line: line, Message: fmt.Sprintf("job %s keeps artifact %s itself", job.Name, t.Name)}
			case slices.ContainsFunc(job.Takes[:j], func(other jobs.TakenArtifact) bool { return other.Name == t.Name }):
				return &SettingsError{Line: line, Message: fmt.Sprintf("job %s takes artifact %s twice", job.Name, t.Name)}
			case !slices.Contains(job.Permissions, "repo.read"):
				return &SettingsError{Line: line, Message: fmt.Sprintf("job %s needs permission repo.read to take artifacts", job.Name)}
			default:
				all[i].Takes[j].Job = from
				takesFrom[job.Name] = append(takesFrom[job.Name], from)
			}
		}
	}
	for _, job := range all {
		for j, t := range job.Takes {
			if reaches(takesFrom, t.Job, job.Name, map[string]bool{}) {
				return &SettingsError{Line: takeLine(node, job.Name, j),
					Message: fmt.Sprintf("job %s waits for itself, through the artifacts jobs take", job.Name)}
			}
		}
	}
	return nil
}

// reaches reports whether job to is among those from waits for, directly or through them.
func reaches(takesFrom map[string][]string, from, to string, seen map[string]bool) bool {
	for _, next := range takesFrom[from] {
		if next == to {
			return true
		}
		if !seen[next] {
			if seen[next] = true; reaches(takesFrom, next, to, seen) {
				return true
			}
		}
	}
	return false
}

// takeLine is the line where job takes its nth artifact, in the file's jobs.
func takeLine(node *yaml.Node, job string, n int) int {
	return valueOf(artifactItems(node, job, "artifactName")[n], "artifactName").Line
}
