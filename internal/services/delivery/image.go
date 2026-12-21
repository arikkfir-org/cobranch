package delivery

import (
	"fmt"
	"regexp"
	"strings"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/jobs"
)

// ImageLayoutsDir is where an image root's pod holds the artifact it takes, in a directory of the artifact's name.
const ImageLayoutsDir = "/cobranch-image"

// ImageRoot is an image root ready to copy, with every variable expanded: its name, the names of the roots it depends
// on, the image it copies, Source, a reference with a tag or a digest, where the image goes, Destinations, each a
// reference with a tag in the environment's registry, and the credentials that sign in to each side's registry, nil
// for one that needs none: the source's are those the environment names for the source's host. Digest is the digest
// a delivery recorded for the source, which a look at what the delivery published holds every destination to; empty
// for a delivery of a commit, whose pod asks the source's registry. Artifact, in a reference's place, is the artifact
// the image comes from, an OCI image layout its pod unpacks at the artifact's Target, with the run that kept it once
// the root starts; Source then says which, for people.
type ImageRoot struct {
	Name                   string                    `json:"name"`
	DependsOn              []string                  `json:"dependsOn,omitempty"`
	Source                 string                    `json:"source"`
	Artifact               *jobs.TakenArtifact       `json:"artifact,omitempty"`
	Digest                 string                    `json:"digest,omitempty"`
	Destinations           []string                  `json:"destinations"`
	SourceCredentials      *code.RegistryCredentials `json:"sourceCredentials,omitempty"`
	DestinationCredentials *code.RegistryCredentials `json:"destinationCredentials,omitempty"`
}

// The parts of an image's reference, as registries take them.
var (
	imageRepository = regexp.MustCompile(`^[a-z0-9]+([._-]+[a-z0-9]+)*(/[a-z0-9]+([._-]+[a-z0-9]+)*)*$`)
	imageTag        = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$`)
	imageSource     = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?(:[0-9]{1,5})?(/[a-z0-9]+([._-]+[a-z0-9]+)*)+(:[A-Za-z0-9_][A-Za-z0-9._-]{0,127}|@sha256:[a-f0-9]{64})$`)
)

// maxImageReference is the longest reference an image root names, once expanded.
const maxImageReference = 512

// planImage expands one image root's variables, in its source, its repository and its tags, checks each, and joins
// the repository and the tags to the registry target publishes to.
func planImage(r code.Root, target code.Target, vars map[string]string) (ImageRoot, error) {
	p := ImageRoot{Name: r.Name, DependsOn: r.DependsOn, DestinationCredentials: target.Image.Credentials}
	if err := planSource(&p, r.Image, target, vars); err != nil {
		return ImageRoot{}, err
	}
	repository, err := code.Expand(r.Image.Repository, vars)
	if err != nil {
		return ImageRoot{}, fmt.Errorf("repository: %w", err)
	}
	if !imageRepository.MatchString(repository) {
		return ImageRoot{}, fmt.Errorf("repository %q is no repository: lowercase letters and digits, with '.', '_', '-' and '/' between them", repository)
	}
	for _, t := range r.Image.Tags {
		tag, err := code.Expand(t, vars)
		if err != nil {
			return ImageRoot{}, fmt.Errorf("tag %s: %w", t, err)
		}
		if !imageTag.MatchString(tag) {
			return ImageRoot{}, fmt.Errorf("tag %q is no tag: at most 128 letters, digits, '_', '.' and '-', starting with none of the last two", tag)
		}
		destination := strings.TrimSuffix(target.Image.Registry, "/") + "/" + repository + ":" + tag
		if len(destination) > maxImageReference {
			return ImageRoot{}, fmt.Errorf("%s is longer than a reference may be, %d characters", destination, maxImageReference)
		}
		p.Destinations = append(p.Destinations, destination)
	}
	return p, nil
}

// planSource sets where p's image comes from: the artifact root names, or its reference, expanded and checked, with
// the credentials target names for its host.
func planSource(p *ImageRoot, root *code.ImageRoot, target code.Target, vars map[string]string) error {
	if root.Artifact != nil {
		artifact := *root.Artifact
		artifact.Target = ImageLayoutsDir + "/" + artifact.Name
		p.Artifact = &artifact
		return nil
	}
	var err error
	if p.Source, err = code.Expand(root.Source, vars); err != nil {
		return fmt.Errorf("source: %w", err)
	}
	if len(p.Source) > maxImageReference || !imageSource.MatchString(p.Source) {
		return fmt.Errorf("source %q is no image: name its registry, its repository and a tag or a digest, such as registry.example.com/acme/api:1.2.3", p.Source)
	}
	// Only the host the environment names gets its credentials, whatever source the branch wrote.
	host, _, _ := strings.Cut(p.Source, "/")
	if credentials, ok := target.Image.Sources[host]; ok {
		p.SourceCredentials = &credentials
	}
	return nil
}

// Recorded is root as a look at what a delivery published takes it: its destinations held to digest, the digest that
// delivery's pod recorded for the source, and its source named by that digest, whatever its tag holds by now, so a
// copy that repairs a destination brings the image the delivery published. An artifact's source is the run that
// delivery took it from already.
func Recorded(root ImageRoot, digest string) ImageRoot {
	if root.Artifact != nil {
		root.Digest = digest
		return root
	}
	repository, _, _ := strings.Cut(root.Source, "@")
	if slash := strings.LastIndex(repository, "/"); strings.LastIndex(repository, ":") > slash {
		repository = repository[:strings.LastIndex(repository, ":")]
	}
	root.Source, root.Digest = repository+"@"+digest, digest
	return root
}
