package images

import (
	"fmt"

	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
	"oras.land/oras-go/v2/registry/remote/retry"

	"cobranch.dev/internal/services/delivery"
)

// userAgent names Cobranch to the registries it reaches.
const userAgent = "cobranch"

// Remote opens the repository reference names in its registry, over TLS alone, signed in with login, or as nobody
// without one: an Opener.
func Remote(reference string, login *delivery.RegistryLogin) (oras.Target, string, error) {
	repository, err := remote.NewRepository(reference)
	if err != nil {
		return nil, "", fmt.Errorf("%s is no image's reference: %w", reference, err)
	}
	if repository.Reference.Reference == "" {
		return nil, "", fmt.Errorf("%s names no tag or digest", reference)
	}
	client := &auth.Client{Client: retry.DefaultClient, Cache: auth.NewCache()}
	client.SetUserAgent(userAgent)
	if login != nil {
		client.Credential = auth.StaticCredential(repository.Reference.Host(), auth.Credential{Username: login.Username, Password: login.Password})
	}
	repository.Client = client
	return repository, repository.Reference.Reference, nil
}
