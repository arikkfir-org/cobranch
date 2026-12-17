package cluster

import "fmt"

// Owner is the environment of an installation whose namespace a delivery uses, as the labels Cobranch writes on the
// namespaces it makes say, and those an operator writes by hand to hand a namespace over.
type Owner struct {
	Installation string
	Environment  string
}

// Refusal says why the environment may not use namespace name, whose labels are labels: it is another installation's
// or another environment's, or Cobranch didn't make it, and saying how to hand it over then; empty for owner's own.
// Cobranch delivers into, and deletes, only the namespaces it made for the environment, or that an operator handed
// over to it, never one it merely finds.
func (o Owner) Refusal(name string, labels map[string]string) string {
	installation, environment := labels[InstallationLabel], labels[EnvironmentLabel]
	switch {
	case installation == o.Installation && environment == o.Environment:
		return ""
	case installation != "" && installation != o.Installation:
		return fmt.Sprintf("namespace %s is another installation's", name)
	case environment != "" && environment != o.Environment:
		return fmt.Sprintf("namespace %s is another environment's", name)
	}
	return fmt.Sprintf("namespace %s is there, and Cobranch didn't make it for this environment: to hand it over, label it %s=%s and %s=%s",
		name, InstallationLabel, o.Installation, EnvironmentLabel, o.Environment)
}
