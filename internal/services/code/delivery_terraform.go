package code

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.yaml.in/yaml/v3"
)

// TerraformRoot is what a Terraform root sets beside its path: Vars, its input variables, each passed as -var, whose
// values may name Variables, and Env, its process's environment variables, which no other root's process sees.
type TerraformRoot struct {
	Vars map[string]string   `json:"vars,omitempty"`
	Env  map[string]EnvValue `json:"env,omitempty"`
}

// EnvValue is the value of an environment variable of a Terraform root: Value, which may name Variables, or the
// secret SecretID names, which the environment's principal must be able to read, and which a Terraform root of the
// default branch's file must name too.
type EnvValue struct {
	Value    string     `json:"value,omitempty"`
	SecretID *uuid.UUID `json:"secretID,omitempty"`
}

// TerraformOptions are how an environment runs its Terraform roots: the Image their pod's container runs, which must
// hold Command, terraform when empty, and how often they are planned for drift, DriftInterval; zero leaves it to the
// installation. They count at the default branch's tip only, as the target that holds them does.
type TerraformOptions struct {
	Image         string        `json:"image"`
	Command       string        `json:"command,omitempty"`
	DriftInterval time.Duration `json:"driftInterval,omitempty"`
}

// DefaultTerraformCommand is the command a Terraform root runs where its options name none.
const DefaultTerraformCommand = "terraform"

// terraformCommand is a command a Terraform root may run: a name on the image's PATH, or a path in it.
var terraformCommand = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,128}$`)

// imageReference is a container image's reference, loosely: no spaces, no control characters.
var imageReference = regexp.MustCompile(`^[^\s\x00-\x1f]{1,512}$`)

// terraformVarName is a Terraform input variable's name.
var terraformVarName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,127}$`)

// terraformSettings reads the image, the command and the drift interval node, a terraform key's mapping, sets, over
// defaults.
func terraformSettings(node *yaml.Node, defaults TerraformOptions) (TerraformOptions, error) {
	o := defaults
	if err := onlyKeys(node, "terraform", "image", "command", "driftInterval"); err != nil {
		return o, err
	}
	if n := valueOf(node, "image"); n != nil && !isNull(n) {
		if n.Kind != yaml.ScalarNode || n.Tag != "!!str" || !imageReference.MatchString(n.Value) {
			return o, &SettingsError{Line: n.Line, Message: "image must be the image its Terraform roots run in"}
		}
		o.Image = n.Value
	}
	if n := valueOf(node, "command"); n != nil && !isNull(n) {
		if n.Kind != yaml.ScalarNode || n.Tag != "!!str" || !terraformCommand.MatchString(n.Value) {
			return o, &SettingsError{Line: n.Line, Message: "command must be the command the image runs, such as terraform or tofu"}
		}
		o.Command = n.Value
	}
	if n := valueOf(node, "driftInterval"); n != nil && !isNull(n) {
		var err error
		if o.DriftInterval, err = driftInterval(n); err != nil {
			return o, err
		}
	}
	return o, nil
}

// terraformRoot reads what a Terraform root's mapping, node, sets beside its path: its vars and its env.
func terraformRoot(node *yaml.Node) (*TerraformRoot, error) {
	r := &TerraformRoot{}
	var err error
	if r.Vars, err = terraformVars(valueOf(node, "vars")); err != nil {
		return nil, err
	}
	if r.Env, err = terraformEnv(valueOf(node, "env")); err != nil {
		return nil, err
	}
	return r, nil
}

// terraformVars reads a Terraform root's vars: its input variables' names, each mapped to a string, a number or a
// boolean, as -var takes them; a string may name Variables.
func terraformVars(node *yaml.Node) (map[string]string, error) {
	if node == nil || isNull(node) {
		return nil, nil
	}
	if node.Kind != yaml.MappingNode {
		return nil, &SettingsError{Line: node.Line, Message: "vars must map input variables to their values"}
	}
	if err := uniqueKeys(node, "vars"); err != nil {
		return nil, err
	}
	vars := make(map[string]string, len(node.Content)/2)
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		if key.Kind != yaml.ScalarNode || !terraformVarName.MatchString(key.Value) {
			return nil, &SettingsError{Line: key.Line, Message: fmt.Sprintf("%q is no input variable's name", key.Value)}
		}
		if value.Kind != yaml.ScalarNode || isNull(value) {
			return nil, &SettingsError{Line: value.Line, Message: fmt.Sprintf("var %s must be a string, a number or a boolean", key.Value)}
		}
		if err := checkVariables(value.Value, "var", nil); err != nil {
			return nil, &SettingsError{Line: value.Line, Message: err.Error()}
		}
		vars[key.Value] = value.Value
	}
	return vars, nil
}

// terraformEnv reads a Terraform root's env: environment variables' names, none of Cobranch's own COBRANCH_, each
// mapped to a string, which may name Variables, or to {secret: <ID>}.
func terraformEnv(node *yaml.Node) (map[string]EnvValue, error) {
	if node == nil || isNull(node) {
		return nil, nil
	}
	if node.Kind != yaml.MappingNode {
		return nil, &SettingsError{Line: node.Line, Message: "env must map environment variables to their values"}
	}
	if err := uniqueKeys(node, "env"); err != nil {
		return nil, err
	}
	env := make(map[string]EnvValue, len(node.Content)/2)
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		if !envName.MatchString(key.Value) || strings.HasPrefix(strings.ToUpper(key.Value), "COBRANCH_") {
			return nil, &SettingsError{Line: key.Line, Message: fmt.Sprintf("%q is no environment variable a root may set", key.Value)}
		}
		v, err := envValue(key.Value, value)
		if err != nil {
			return nil, err
		}
		env[key.Value] = v
	}
	return env, nil
}

// envValue reads one environment variable's value, node: a string, or a mapping that names a secret by its ID.
func envValue(name string, node *yaml.Node) (EnvValue, error) {
	message := fmt.Sprintf("env %s must be a string, or {secret: <a secret's ID>}", name)
	switch node.Kind {
	case yaml.ScalarNode:
		if node.Tag != "!!str" {
			return EnvValue{}, &SettingsError{Line: node.Line, Message: message}
		}
		if err := checkVariables(node.Value, "variable", nil); err != nil {
			return EnvValue{}, &SettingsError{Line: node.Line, Message: err.Error()}
		}
		return EnvValue{Value: node.Value}, nil
	case yaml.MappingNode:
		if err := onlyKeys(node, "env "+name, "secret"); err != nil {
			return EnvValue{}, err
		}
		secret := valueOf(node, "secret")
		if secret == nil {
			return EnvValue{}, &SettingsError{Line: node.Line, Message: message}
		}
		id, err := uuidOf(secret, "a secret is named by its ID")
		if err != nil {
			return EnvValue{}, err
		}
		return EnvValue{SecretID: &id}, nil
	}
	return EnvValue{}, &SettingsError{Line: node.Line, Message: message}
}
