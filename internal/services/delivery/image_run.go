package delivery

import "cobranch.dev/internal/services/code"

// ImageAction is what a delivery's pod does with its image root.
type ImageAction string

// What a pod does with its image root: a delivery of a commit, and a look at what one published, copy the source to
// each destination that doesn't hold it, and a delivery or a look in dry mode only looks at which don't.
const (
	ImagePublish ImageAction = "publish"
	ImageLook    ImageAction = "look"
)

// ImageRun is what a delivery's pod does with one image root, as the controller hands it over: what to do, the image
// it copies, where to, and how it signs in to each side's registry, the secrets read. Digest is the digest every
// destination must hold when a delivery recorded one: the pod then reaches the source only to copy.
type ImageRun struct {
	Action                 ImageAction    `json:"action"`
	Name                   string         `json:"name"`
	Source                 string         `json:"source"`
	Digest                 string         `json:"digest,omitempty"`
	Destinations           []string       `json:"destinations"`
	SourceCredentials      *RegistryLogin `json:"sourceCredentials,omitempty"`
	DestinationCredentials *RegistryLogin `json:"destinationCredentials,omitempty"`
}

// RegistryLogin signs in to a container registry: a username and a password, as they are sent, or IDToken in the
// password's place, which says how the pod gets one.
type RegistryLogin struct {
	Username string                `json:"username"`
	Password string                `json:"password,omitempty"`
	IDToken  *code.RegistryIDToken `json:"idToken,omitempty"`
}
