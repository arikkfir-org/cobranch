package images

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content/oci"

	"cobranch.dev/internal/services/delivery"
)

// Layout is an Opener of the OCI image layout in dir, an artifact a job kept, which restore puts there first: it
// answers the layout and the digest of the one image, or image index, its index.json lists. A layout that lists none
// or several is refused, since nothing says which a root publishes.
func Layout(dir string, restore func() error) Opener {
	return func(string, *delivery.RegistryLogin) (oras.Target, string, error) {
		if err := restore(); err != nil {
			return nil, "", err
		}
		content, err := os.ReadFile(filepath.Join(dir, "index.json")) //nolint:gosec // the pod's own volume
		if err != nil {
			return nil, "", fmt.Errorf("the artifact is no OCI image layout: %w", err)
		}
		var index ocispec.Index
		if err := json.Unmarshal(content, &index); err != nil {
			return nil, "", fmt.Errorf("the artifact is no OCI image layout: reading its index.json: %w", err)
		}
		if len(index.Manifests) != 1 {
			return nil, "", fmt.Errorf("the artifact's layout lists %d images, and a root publishes one image or one image index", len(index.Manifests))
		}
		store, err := oci.New(dir)
		if err != nil {
			return nil, "", fmt.Errorf("opening the artifact's layout: %w", err)
		}
		return store, index.Manifests[0].Digest.String(), nil
	}
}
