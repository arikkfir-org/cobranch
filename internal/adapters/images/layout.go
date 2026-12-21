package images

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content/oci"

	"cobranch.dev/internal/services/delivery"
)

// Layout is a SourceOpener of the OCI image layout in dir, an artifact a job kept, which restore puts there first: it
// answers the layout, to read alone, and the digest of the one image, or image index, its index.json lists. A layout
// that lists none or several is refused, since nothing says which a root publishes. The artifact is a job's to
// write, links included, so the layout is read through an os.Root of dir: a link that leaves it is refused.
func Layout(dir string, restore func(ctx context.Context) error) SourceOpener {
	return func(ctx context.Context, _ string, _ *delivery.RegistryLogin) (oras.ReadOnlyTarget, string, error) {
		if err := restore(ctx); err != nil {
			return nil, "", err
		}
		// Open until the pod ends: the copy reads through it.
		root, err := os.OpenRoot(dir)
		if err != nil {
			return nil, "", fmt.Errorf("opening the artifact's directory: %w", err)
		}
		content, err := fs.ReadFile(root.FS(), "index.json")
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
		store, err := oci.NewFromFS(ctx, root.FS())
		if err != nil {
			return nil, "", fmt.Errorf("opening the artifact's layout: %w", err)
		}
		return store, index.Manifests[0].Digest.String(), nil
	}
}
