package deliverer

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/delivery"
)

// Buckets are the bucket roots a delivery's pods publish, as its claim planned them: the commit whose roots these
// are, and the roots, in order
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/bucket-delivery.mdx).
type Buckets struct {
	Commit string                `json:"commit"`
	Roots  []delivery.BucketRoot `json:"roots"`
}

// The variables of a bucket root's pod, which config.Bucket reads. envIDTokenURL is among them when the bucket takes
// an ID token.
const (
	envBucketRun       = "COBRANCH_BUCKET"
	envBucketReportURL = "COBRANCH_BUCKET_REPORT_URL"
)

// bucketRoot is the root named name of buckets; false without it.
func bucketRoot(buckets *Buckets, name string) (delivery.BucketRoot, bool) {
	if buckets == nil {
		return delivery.BucketRoot{}, false
	}
	i := slices.IndexFunc(buckets.Roots, func(r delivery.BucketRoot) bool { return r.Name == name })
	if i < 0 {
		return delivery.BucketRoot{}, false
	}
	return buckets.Roots[i], true
}

// bucketPod is what the pod of d's bucket root gets, reporting to deliveryURL, one of the REST API's deliveries,
// with the values its logs must mask: it publishes for a delivery, and only looks for a dry one. The key it signs in
// with is a secret the target reads as a run's job reads its own; a bucket that takes an ID token has no key here,
// and the pod asks deliveryURL for the token. It answers why it can't when the root should fail for it.
func (s *Service) bucketPod(ctx context.Context, d Delivery, root Root, deliveryURL string) (map[string]string, []string, string, error) {
	planned, ok := bucketRoot(d.Buckets, root.Name)
	if !ok || planned.Artifact == nil || planned.Credentials == nil {
		return nil, nil, "the delivery planned no bucket root of that name", nil
	}
	env := d.environment()
	run := delivery.BucketRun{Action: delivery.BucketPublish, Name: planned.Name, Source: planned.Source, Artifact: *planned.Artifact,
		// The repository's runs are beside its deliveries.
		RunsURL: deliveryURL[:strings.LastIndex(deliveryURL, "/deliveries/")] + "/runs",
		Bucket:  planned.Bucket, URL: planned.URL, Prefix: planned.Prefix, DeleteAbsent: planned.DeleteAbsent, Headers: planned.Headers,
		Credentials: delivery.BucketLogin{IDToken: planned.Credentials.IDToken}}
	if d.DryRun {
		run.Action = delivery.BucketLook
	}
	podEnv := map[string]string{envBucketReportURL: deliveryURL + "/bucket-roots"}
	var masked []string
	if id := planned.Credentials.KeySecretID; id != nil {
		values, why, err := s.rootSecrets(ctx, env, []uuid.UUID{*id}, "bucket root "+root.Name)
		if err != nil || why != "" {
			return nil, nil, why, err
		}
		run.Credentials.Key = string(values[*id].Value)
		masked = append(masked, run.Credentials.Key)
	} else {
		podEnv[envIDTokenURL] = deliveryURL + "/id-token"
	}
	encoded, err := json.Marshal(run)
	if err != nil {
		return nil, nil, "", fmt.Errorf("encoding environment %s's bucket root %s: %w", env.ID, root.Name, err)
	}
	podEnv[envBucketRun] = string(encoded)
	return podEnv, masked, "", nil
}

// BucketDrift lists how the objects of bucket roots differ from their files, as their pods reported them: each
// object a look found missing, changed or without a file, and each a look wrote again or deleted. Nothing when
// every object is as its file is.
func BucketDrift(reports []code.BucketRootReport) []string {
	var differences []string
	for _, r := range reports {
		for _, o := range r.Objects {
			switch o.State {
			case code.ObjectMissing:
				differences = append(differences, "object "+o.Key+" of "+r.Destination+" is missing")
			case code.ObjectDiffers:
				differences = append(differences, "object "+o.Key+" of "+r.Destination+" differs")
			case code.ObjectExtra:
				differences = append(differences, "object "+o.Key+" of "+r.Destination+" has no file")
			case code.ObjectDeleted:
				differences = append(differences, "object "+o.Key+" of "+r.Destination+" had no file, and is deleted")
			case code.ObjectWritten:
				differences = append(differences, "object "+o.Key+" of "+r.Destination+" was missing or changed, and is written again")
			}
		}
	}
	return differences
}
