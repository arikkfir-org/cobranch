package code

import (
	"fmt"
	"regexp"

	"go.yaml.in/yaml/v3"
)

// ImageRoot is what an image root sets: Source, the image a job pushed, as a reference with a tag or a digest;
// Repository, where it goes within the environment's registry; and Tags, the tags it takes there. Each may name
// Variables. It names no credentials: a branch declares it, and a branch must not say which secret goes to which
// host. A delivery copies the image, it builds nothing
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/image-delivery.md).
type ImageRoot struct {
	Source     string   `json:"source"`
	Repository string   `json:"repository"`
	Tags       []string `json:"tags"`
}

// RegistryCredentials sign in to a container registry: a username and a password, each a value or the secret its
// SecretID names, which the environment's principal must be able to read.
type RegistryCredentials struct {
	Username EnvValue `json:"username"`
	Password EnvValue `json:"password"`
}

// ImageOptions are where an environment publishes its image roots: Registry, a registry's host, with a port and a
// path under which the roots' repositories go when it has them, and the Credentials that sign in to it, nil for one
// that takes pushes from anyone; and Sources, the credentials that sign in to the registries its roots copy from, by
// each registry's host, with its port if it has one. A source on a host Sources doesn't name is read as anyone. They
// count at the default branch's tip only, as the target that holds them does, so a branch can neither publish to
// another environment's registry nor send a registry's credentials to a host of its choosing.
type ImageOptions struct {
	Registry    string                         `json:"registry"`
	Credentials *RegistryCredentials           `json:"credentials,omitempty"`
	Sources     map[string]RegistryCredentials `json:"sources,omitempty"`
}

// MaxImageTags is the most tags an image root publishes.
const MaxImageTags = 20

// imageRegistry is a registry an environment publishes to: a host, a port and a path, lower-case, without a scheme.
var imageRegistry = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?(:[0-9]{1,5})?(/[a-z0-9]+([._-]+[a-z0-9]+)*)*$`)

// imageHost is a registry's host, with its port if it has one, lower-case.
var imageHost = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?(:[0-9]{1,5})?$`)

// imageSettings reads the registry, its credentials and the sources' credentials node, an image key's mapping, sets,
// over defaults: a source's host it names replaces defaults' of that host, and the others stay.
func imageSettings(node *yaml.Node, defaults ImageOptions) (ImageOptions, error) {
	o := defaults
	if err := onlyKeys(node, "image", "registry", "credentials", "sources"); err != nil {
		return o, err
	}
	sources, err := imageSources(valueOf(node, "sources"), defaults.Sources)
	if err != nil {
		return o, err
	}
	o.Sources = sources
	if n := valueOf(node, "registry"); n != nil && !isNull(n) {
		if n.Kind != yaml.ScalarNode || n.Tag != "!!str" || !imageRegistry.MatchString(n.Value) {
			return o, &SettingsError{Line: n.Line, Message: "registry must be a registry's host, with its port and a path if it has them, such as registry.example.com/acme"}
		}
		o.Registry = n.Value
	}
	if n := valueOf(node, "credentials"); n != nil && !isNull(n) {
		credentials, err := registryCredentials("credentials", n)
		if err != nil {
			return o, err
		}
		o.Credentials = credentials
	}
	return o, nil
}

// imageSources reads the credentials of the registries image roots copy from, by host, from node, a sources key's
// mapping, over defaults; defaults alone without one.
func imageSources(node *yaml.Node, defaults map[string]RegistryCredentials) (map[string]RegistryCredentials, error) {
	if node == nil || isNull(node) {
		return defaults, nil
	}
	if node.Kind != yaml.MappingNode {
		return nil, &SettingsError{Line: node.Line, Message: "sources must map registries' hosts to their credentials"}
	}
	sources := map[string]RegistryCredentials{}
	for host, credentials := range defaults {
		sources[host] = credentials
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		host := node.Content[i]
		if !imageHost.MatchString(host.Value) {
			return nil, &SettingsError{Line: host.Line, Message: "a source is named by its registry's host, with its port if it has one, such as registry.example.com"}
		}
		credentials, err := registryCredentials(host.Value, node.Content[i+1])
		if err != nil {
			return nil, err
		}
		sources[host.Value] = *credentials
	}
	return sources, nil
}

// imageRoot reads what an image root named name sets in its mapping, node: its source, its repository and its
// tags.
func imageRoot(name string, node *yaml.Node) (*ImageRoot, error) {
	r := &ImageRoot{}
	for _, field := range []struct {
		key  string
		into *string
	}{{"source", &r.Source}, {"repository", &r.Repository}} {
		n := valueOf(node, field.key)
		if n == nil || isNull(n) {
			return nil, &SettingsError{Line: node.Line, Message: name + " needs a " + field.key}
		}
		var err error
		if *field.into, err = templated(n, field.key, nil); err != nil {
			return nil, err
		}
	}
	tags := valueOf(node, "tags")
	if tags == nil || isNull(tags) {
		return nil, &SettingsError{Line: node.Line, Message: name + " needs tags"}
	}
	var err error
	if r.Tags, err = distinctList(tags, "tags", "tags must list one or more tags", anyText); err != nil {
		return nil, err
	}
	if len(r.Tags) > MaxImageTags {
		return nil, &SettingsError{Line: tags.Line, Message: fmt.Sprintf("tags lists %d tags, and a root publishes %d at most", len(r.Tags), MaxImageTags)}
	}
	for i, tag := range r.Tags {
		if err := checkVariables(tag, "tag", nil); err != nil {
			return nil, &SettingsError{Line: tags.Content[i].Line, Message: err.Error()}
		}
	}
	return r, nil
}

// registryCredentials reads a registry's credentials from node, the mapping of key: a username and a password, each a
// string or {secret: <ID>}.
func registryCredentials(key string, node *yaml.Node) (*RegistryCredentials, error) {
	if err := onlyKeys(node, key, "username", "password"); err != nil {
		return nil, err
	}
	c := &RegistryCredentials{}
	for _, field := range []struct {
		name string
		into *EnvValue
	}{{"username", &c.Username}, {"password", &c.Password}} {
		n := valueOf(node, field.name)
		if n == nil || isNull(n) {
			return nil, &SettingsError{Line: node.Line, Message: key + " needs a username and a password"}
		}
		message := fmt.Sprintf("%s's %s must be a string, or {secret: <a secret's ID>}", key, field.name)
		switch n.Kind {
		case yaml.ScalarNode:
			if n.Tag != "!!str" || n.Value == "" {
				return nil, &SettingsError{Line: n.Line, Message: message}
			}
			// Literal: a password may hold ${, and no variable belongs in either.
			field.into.Value = n.Value
		case yaml.MappingNode:
			if err := onlyKeys(n, key+"'s "+field.name, "secret"); err != nil {
				return nil, err
			}
			secret := valueOf(n, "secret")
			if secret == nil {
				return nil, &SettingsError{Line: n.Line, Message: message}
			}
			id, err := uuidOf(secret, "a secret is named by its ID")
			if err != nil {
				return nil, err
			}
			field.into.SecretID = &id
		default:
			return nil, &SettingsError{Line: n.Line, Message: message}
		}
	}
	return c, nil
}

// kubernetesRootCount is how many of roots a cluster takes: all but the Terraform roots and the image roots.
func kubernetesRootCount(roots []Root) int {
	count := 0
	for _, r := range roots {
		if r.Terraform == nil && r.Image == nil {
			count++
		}
	}
	return count
}

// environmentImage reads where the environment named name publishes the file's image roots, from its image key over
// defaults, into t: nothing in a file that declares none, where it takes no image key, and a registry in one that
// does.
func environmentImage(name string, node *yaml.Node, defaults ImageOptions, declaresImage bool, t *Target) error {
	image := valueOf(node, "image")
	set := image != nil && !isNull(image)
	switch {
	case !declaresImage && set:
		return &SettingsError{Line: image.Line, Message: "roots declares no image root, so " + name + " takes no image"}
	case !declaresImage:
		return nil
	}
	o := defaults
	if set {
		var err error
		if o, err = imageSettings(image, defaults); err != nil {
			return err
		}
	}
	if o.Registry == "" {
		return &SettingsError{Line: node.Line, Message: "roots declares an image root, so " + name + " needs image's registry, its own or options'"}
	}
	t.Image = &o
	return nil
}
