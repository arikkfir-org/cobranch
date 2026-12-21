package code

import (
	"fmt"
	"path"
	"strings"

	"go.yaml.in/yaml/v3"

	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/system/config"
)

// parseArtifacts reads a job's artifacts: the directories its runs keep, each with a name of its own.
func parseArtifacts(job *jobs.Job, node *yaml.Node) ([]jobs.Artifact, error) {
	if node == nil || isNull(node) {
		return nil, nil
	}
	if node.Kind != yaml.SequenceNode {
		return nil, &SettingsError{Line: node.Line, Message: "artifacts must be a list"}
	}
	if kind := job.Kind(); kind == jobs.KindWebhook || kind == jobs.KindAgent {
		return nil, &SettingsError{Line: node.Line, Message: "only a pod or a script keeps artifacts"}
	}
	out := make([]jobs.Artifact, 0, len(node.Content))
	for _, item := range node.Content {
		a, err := parseArtifact(item)
		if err != nil {
			return nil, err
		}
		for _, other := range out {
			if within(a.Source, other.Source) || within(other.Source, a.Source) {
				return nil, &SettingsError{Line: item.Line, Message: fmt.Sprintf("source %s and source %s overlap", a.Source, other.Source)}
			}
		}
		out = append(out, a)
	}
	return out, nil
}

// parseArtifact reads one artifact a job keeps. One it takes (artifactName) isn't built yet.
func parseArtifact(node *yaml.Node) (jobs.Artifact, error) {
	a := jobs.Artifact{Required: true}
	if node.Kind != yaml.MappingNode {
		return a, &SettingsError{Line: node.Line, Message: "an artifact needs source"}
	}
	if err := onlyKeys(node, "an artifact", "source", "name", "size", "saveOnFailures", "required", "artifactName", "target"); err != nil {
		return a, err
	}
	if n := valueOf(node, "artifactName"); n != nil {
		return a, &SettingsError{Line: n.Line, Message: "taking an artifact is not available yet"}
	}
	source := valueOf(node, "source")
	if source == nil || source.Kind != yaml.ScalarNode || !path.IsAbs(source.Value) || path.Clean(source.Value) != source.Value {
		return a, &SettingsError{Line: node.Line, Message: "source must be a directory's absolute path, such as /app/dist"}
	}
	a.Source, a.Name = source.Value, path.Base(source.Value)
	// A volume there would hide what every run's pod holds.
	if a.Source == "/" || a.Source == "/workspace" || within(a.Source, "/cobranch") {
		return a, &SettingsError{Line: source.Line, Message: "source can't be /, /workspace or in /cobranch, which every run's pod holds"}
	}
	if n := valueOf(node, "name"); n != nil {
		a.Name, source = n.Value, n
	}
	if !artifactName.MatchString(a.Name) {
		return a, &SettingsError{Line: source.Line, Message: "name must be a file's name of up to 100 letters, digits, dots, dashes and underscores"}
	}
	if n := valueOf(node, "size"); n != nil {
		var size config.Size
		if n.Kind != yaml.ScalarNode || size.Decode(n.Value) != nil {
			return a, &SettingsError{Line: n.Line, Message: "size must be a size such as 2Gi"}
		}
		a.Size = int64(size)
	}
	for key, into := range map[string]*bool{"saveOnFailures": &a.SaveOnFailures, "required": &a.Required} {
		if n := valueOf(node, key); n != nil && (n.Kind != yaml.ScalarNode || n.Tag != "!!bool" || n.Decode(into) != nil) {
			return a, &SettingsError{Line: n.Line, Message: key + " must be true or false"}
		}
	}
	return a, nil
}

// within reports whether dir is parent or inside it.
func within(dir, parent string) bool {
	return dir == parent || strings.HasPrefix(dir, strings.TrimSuffix(parent, "/")+"/")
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
		job, items := node.Content[i].Value, valueOf(node.Content[i+1], "artifacts")
		for j, a := range kept[job] {
			if other, taken := keeper[a.Name]; taken {
				return &SettingsError{Line: items.Content[j].Line, Message: fmt.Sprintf("artifact %s is kept twice, by job %s and job %s", a.Name, other, job)}
			}
			keeper[a.Name] = job
		}
	}
	return nil
}
