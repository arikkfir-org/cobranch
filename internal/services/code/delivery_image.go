package code

import (
	"fmt"
	"net/url"
	"regexp"
	"time"

	"go.yaml.in/yaml/v3"

	"cobranch.dev/internal/services/idtokens"
	"cobranch.dev/internal/services/jobs"
)

// ImageRoot is what an image root sets: Source, the image a job pushed, as a reference with a tag or a digest, or in
// its place Artifact, the artifact a job of the file keeps the image in, as an OCI image layout; Repository, where it
// goes within the environment's registry; and Tags, the tags it takes there. Each may name Variables but the
// artifact. It names no credentials: a branch declares it, and a branch must not say which secret goes to which
// host. A delivery copies the image, it builds nothing
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/image-delivery.mdx).
type ImageRoot struct {
	Source     string              `json:"source,omitempty"`
	Artifact   *jobs.TakenArtifact `json:"artifact,omitempty"`
	Repository string              `json:"repository"`
	Tags       []string            `json:"tags"`
}

// RegistryCredentials sign in to a container registry: a username, and a password or, in its place, IDToken, which
// says how the root's pod gets one. The username and the password are each a value or the secret its SecretID names,
// which the environment's principal must be able to read.
type RegistryCredentials struct {
	Username EnvValue         `json:"username"`
	Password EnvValue         `json:"password"`
	IDToken  *RegistryIDToken `json:"idToken,omitempty"`
}

// RegistryIDToken is how an image root's pod gets a registry's password without Cobranch storing one: it asks
// Cobranch for the delivery's ID token for Audience, as a delivery's Terraform roots do, and exchanges it at Exchange
// for an access token, which is the password
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/image-delivery.mdx#id-tokens).
type RegistryIDToken struct {
	Audience string        `json:"audience"`
	Exchange TokenExchange `json:"exchange"`
}

// TokenExchange is an OAuth 2.0 token exchange (RFC 8693) that takes an ID token and answers an access token: URL,
// the token endpoint, over HTTPS; Audience, whom the access token is for, as the endpoint names it; and Scope, the
// scopes asked for, empty for none.
type TokenExchange struct {
	URL      string `json:"url"`
	Audience string `json:"audience"`
	Scope    string `json:"scope,omitempty"`
}

// ImageOptions are where an environment publishes its image roots: Registry, a registry's host, with a port and a
// path under which the roots' repositories go when it has them, and the Credentials that sign in to it, nil for one
// that takes pushes from anyone; and Sources, the credentials that sign in to the registries its roots copy from, by
// each registry's host, with its port if it has one. A source on a host Sources doesn't name is read as anyone. They
// count at the default branch's tip only, as the target that holds them does, so a branch can neither publish to
// another environment's registry nor send a registry's credentials to a host of its choosing. DriftInterval is how
// often the tags they published are looked at again; zero leaves it to the installation.
type ImageOptions struct {
	Registry      string                         `json:"registry"`
	Credentials   *RegistryCredentials           `json:"credentials,omitempty"`
	Sources       map[string]RegistryCredentials `json:"sources,omitempty"`
	DriftInterval time.Duration                  `json:"driftInterval,omitempty"`
}

// MaxImageTags is the most tags an image root publishes.
const MaxImageTags = 20

// imageRegistry is a registry an environment publishes to: a host, a port and a path, lower-case, without a scheme.
var imageRegistry = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?(:[0-9]{1,5})?(/[a-z0-9]+([._-]+[a-z0-9]+)*)*$`)

// imageHost is a registry's host, with its port if it has one, lower-case.
var imageHost = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?(:[0-9]{1,5})?$`)

// imageSettings reads the registry, its credentials, the sources' credentials and the drift interval node, an image
// key's mapping, sets, over defaults: a source's host it names replaces defaults' of that host, and the others stay.
func imageSettings(node *yaml.Node, defaults ImageOptions) (ImageOptions, error) {
	o := defaults
	var err error
	if err := onlyKeys(node, "image", "registry", "credentials", "sources", "driftInterval"); err != nil {
		return o, err
	}
	if n := valueOf(node, "driftInterval"); n != nil && !isNull(n) {
		if o.DriftInterval, err = driftInterval(n); err != nil {
			return o, err
		}
	}
	if o.Sources, err = imageSources(valueOf(node, "sources"), defaults.Sources); err != nil {
		return o, err
	}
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
		if field.key == "source" && n.Kind == yaml.MappingNode {
			if r.Artifact, err = artifactSource(n, "source must be an image's reference, or artifact: the name of an artifact a job keeps"); err != nil {
				return nil, err
			}
			continue
		}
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

// artifactSource reads a source that names an artifact, {artifact: <name>}, or answers message. resolveArtifacts
// finds its job.
func artifactSource(node *yaml.Node, message string) (*jobs.TakenArtifact, error) {
	if node.Kind != yaml.MappingNode {
		return nil, &SettingsError{Line: node.Line, Message: message}
	}
	if err := onlyKeys(node, "source", "artifact"); err != nil {
		return nil, err
	}
	n := valueOf(node, "artifact")
	if n == nil || n.Kind != yaml.ScalarNode || !artifactName.MatchString(n.Value) {
		return nil, &SettingsError{Line: node.Line, Message: message}
	}
	return &jobs.TakenArtifact{Name: n.Value, Required: true}, nil
}

// resolveArtifacts names, in each image root and bucket root that takes an artifact, the job of the file that keeps
// it, and refuses one no job keeps. node is the file's delivery.
func resolveArtifacts(node *yaml.Node, roots []Root, all []jobs.Job) error {
	keeper := map[string]string{}
	for _, job := range all {
		for _, a := range job.Artifacts {
			keeper[a.Name] = job.Name
		}
	}
	for _, r := range roots {
		kind, a := "image", (*jobs.TakenArtifact)(nil)
		switch {
		case r.Image != nil:
			a = r.Image.Artifact
		case r.Bucket != nil:
			kind, a = "bucket", r.Bucket.Artifact
		}
		if a == nil {
			continue
		}
		if a.Job = keeper[a.Name]; a.Job == "" {
			source := valueOf(valueOf(valueOf(valueOf(node, "roots"), kind), r.Name), "source")
			return &SettingsError{Line: source.Line, Message: fmt.Sprintf("no job keeps artifact %s", a.Name)}
		}
	}
	return nil
}

// registryCredentials reads a registry's credentials from node, the mapping of key: a username, and a password or an
// idToken in its place. The username and the password are each a string or {secret: <ID>}.
func registryCredentials(key string, node *yaml.Node) (*RegistryCredentials, error) {
	if err := onlyKeys(node, key, "username", "password", "idToken"); err != nil {
		return nil, err
	}
	c := &RegistryCredentials{}
	password, idToken := valueOf(node, "password"), valueOf(node, "idToken")
	needs := &SettingsError{Line: node.Line, Message: key + " needs a username, and a password or an idToken"}
	username := valueOf(node, "username")
	if username == nil || isNull(username) {
		return nil, needs
	}
	var err error
	if c.Username, err = registryValue(key+"'s username", username); err != nil {
		return nil, err
	}
	hasPassword, hasIDToken := password != nil && !isNull(password), idToken != nil && !isNull(idToken)
	switch {
	case hasPassword && hasIDToken:
		return nil, &SettingsError{Line: idToken.Line, Message: key + " takes a password or an idToken, not both"}
	case hasPassword:
		c.Password, err = registryValue(key+"'s password", password)
	case hasIDToken:
		c.IDToken, err = registryIDToken(key, idToken)
	default:
		return nil, needs
	}
	if err != nil {
		return nil, err
	}
	return c, nil
}

// registryValue reads what, a registry's username or password, from node: a string or {secret: <ID>}.
func registryValue(what string, node *yaml.Node) (EnvValue, error) {
	message := what + " must be a string, or {secret: <a secret's ID>}"
	switch node.Kind {
	case yaml.ScalarNode:
		if node.Tag != "!!str" || node.Value == "" {
			return EnvValue{}, &SettingsError{Line: node.Line, Message: message}
		}
		// Literal: a password may hold ${, and no variable belongs in either.
		return EnvValue{Value: node.Value}, nil
	case yaml.MappingNode:
		if err := onlyKeys(node, what, "secret"); err != nil {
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

// registryIDToken reads how key's registry takes an ID token in place of a password, from node, an idToken key's
// mapping: the token's audience, and the exchange that turns it into the password.
func registryIDToken(key string, node *yaml.Node) (*RegistryIDToken, error) {
	what := key + "'s idToken"
	if err := onlyKeys(node, what, "audience", "exchange"); err != nil {
		return nil, err
	}
	audience, exchange := valueOf(node, "audience"), valueOf(node, "exchange")
	if audience == nil || isNull(audience) || exchange == nil || isNull(exchange) {
		return nil, &SettingsError{Line: node.Line, Message: what + " needs an audience and an exchange"}
	}
	t := &RegistryIDToken{}
	var err error
	if t.Audience, err = audienceOf(audience, what+"'s audience"); err != nil {
		return nil, err
	}
	if err := onlyKeys(exchange, what+"'s exchange", "url", "audience", "scope"); err != nil {
		return nil, err
	}
	endpoint := valueOf(exchange, "url")
	if endpoint == nil || isNull(endpoint) {
		return nil, &SettingsError{Line: exchange.Line, Message: what + "'s exchange needs a url"}
	}
	if t.Exchange.URL, err = exchangeURL(endpoint, what); err != nil {
		return nil, err
	}
	// The endpoint often names the token's audience another way, so it may differ; the token's own otherwise.
	t.Exchange.Audience = t.Audience
	if n := valueOf(exchange, "audience"); n != nil && !isNull(n) {
		if t.Exchange.Audience, err = audienceOf(n, what+"'s exchange's audience"); err != nil {
			return nil, err
		}
	}
	if n := valueOf(exchange, "scope"); n != nil && !isNull(n) {
		if t.Exchange.Scope, err = stringOf(n, what+"'s exchange's scope must be a string of scopes"); err != nil {
			return nil, err
		}
	}
	return t, nil
}

// audienceOf reads what, an audience, from node: a string of idtokens.MaxAudience characters at most.
func audienceOf(node *yaml.Node, what string) (string, error) {
	message := fmt.Sprintf("%s must be a string of %d characters at most", what, idtokens.MaxAudience)
	audience, err := stringOf(node, message)
	if err != nil {
		return "", err
	}
	if len([]rune(audience)) > idtokens.MaxAudience {
		return "", &SettingsError{Line: node.Line, Message: message}
	}
	return audience, nil
}

// exchangeURL reads the token endpoint of what's exchange from node: an https URL with a host and nothing a request
// would leak or drop, so neither credentials nor a fragment.
func exchangeURL(node *yaml.Node, what string) (string, error) {
	message := what + "'s exchange's url must be an https URL, such as https://sts.example.com/v1/token"
	raw, err := stringOf(node, message)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return "", &SettingsError{Line: node.Line, Message: message}
	}
	return raw, nil
}

// kubernetesRootCount is how many of roots a cluster takes: all but the Terraform, image and bucket roots.
func kubernetesRootCount(roots []Root) int {
	count := 0
	for _, r := range roots {
		if r.Terraform == nil && r.Image == nil && r.Bucket == nil {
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
		return &SettingsError{Line: image.Line, Message: "roots declares no image root for " + name + ", so it takes no image"}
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
		return &SettingsError{Line: node.Line, Message: "roots declares an image root for " + name + ", so it needs image's registry, its own or options', or the root names its environments"}
	}
	t.Image = &o
	return nil
}
