package code

import (
	"regexp"

	"go.yaml.in/yaml/v3"

	"cobranch.dev/internal/services/jobs"
)

var (
	// googleProvider is a workload identity pool provider's resource name, by its project's number, as its audience
	// spells it.
	googleProvider = regexp.MustCompile(`^projects/[0-9]+/locations/global/workloadIdentityPools/[a-z0-9-]{4,32}/providers/[a-z0-9-]{4,32}$`)
	// googleServiceAccount is a service account's email.
	googleServiceAccount = regexp.MustCompile(`^[a-z0-9-]+@[a-z0-9.-]+\.gserviceaccount\.com$`)
)

// parseCloud reads a job's cloud: the clouds its runs find themselves signed in to, each under its own key. Google
// is the only one so far.
func parseCloud(job *jobs.Job, node *yaml.Node) error {
	if node == nil || isNull(node) {
		return nil
	}
	if kind := job.Kind(); kind == jobs.KindWebhook || kind == jobs.KindAgent {
		return &SettingsError{Line: node.Line, Message: "only a pod or a script signs in to a cloud"}
	}
	if node.Kind != yaml.MappingNode {
		return &SettingsError{Line: node.Line, Message: "cloud must name a cloud: only google is supported"}
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if key := node.Content[i]; key.Value != "google" {
			return &SettingsError{Line: key.Line, Message: "cloud " + key.Value + " isn't supported: only google is supported"}
		}
	}
	if err := uniqueKeys(node, "cloud"); err != nil {
		return err
	}
	google, err := parseGoogleCloud(valueOf(node, "google"), node.Line)
	if err != nil {
		return err
	}
	job.Cloud = &jobs.Cloud{Google: google}
	return nil
}

// parseGoogleCloud reads cloud.google, which line holds the cloud key of: the provider whose trust the runs use,
// and the service account they act as, if any.
func parseGoogleCloud(node *yaml.Node, line int) (*jobs.GoogleCloud, error) {
	const providerForm = "provider must be projects/<number>/locations/global/workloadIdentityPools/<pool>/providers/<provider>"
	if node == nil || isNull(node) {
		return nil, &SettingsError{Line: line, Message: "cloud must name a cloud: only google is supported"}
	}
	if err := onlyKeys(node, "cloud.google", "provider", "serviceAccount"); err != nil {
		return nil, err
	}
	n := valueOf(node, "provider")
	if n == nil {
		return nil, &SettingsError{Line: node.Line, Message: "google needs a provider: " + providerForm}
	}
	if n.Kind != yaml.ScalarNode || !googleProvider.MatchString(n.Value) {
		return nil, &SettingsError{Line: n.Line, Message: providerForm}
	}
	out := &jobs.GoogleCloud{Provider: n.Value}
	if n := valueOf(node, "serviceAccount"); n != nil && !isNull(n) {
		if n.Kind != yaml.ScalarNode || !googleServiceAccount.MatchString(n.Value) {
			return nil, &SettingsError{Line: n.Line, Message: "serviceAccount must be a service account's email, such as reader@my-project.iam.gserviceaccount.com"}
		}
		out.ServiceAccount = n.Value
	}
	return out, nil
}
