package buckets

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	"gocloud.dev/blob"
	"gocloud.dev/blob/gcsblob"
	"gocloud.dev/gcp"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/delivery"
)

// gcsScope is what a bucket root's token may do at Google: read and write objects, and nothing of the buckets.
const gcsScope = "https://www.googleapis.com/auth/devstorage.read_write"

// accessTokenLife is how long an exchanged access token is used before the next is asked for: well within the hour
// Google gives one, since the exchange answers no expiry this reads.
const accessTokenLife = 15 * time.Minute

// GCS opens Google Cloud Storage buckets for bucket roots, signed in as the root's credentials alone: it reads
// neither the pod's metadata server nor any default credentials.
type GCS struct {
	// AccessToken exchanges the delivery's ID token for an access token, as settings say: an images.Exchanger does.
	AccessToken func(ctx context.Context, settings code.RegistryIDToken) (string, error)
}

// Open opens the bucket rawURL names, gs://<bucket>, signed in with login: a service account's key, or the access
// token the delivery's ID token is exchanged for, asked again as it ages.
func (g GCS) Open(ctx context.Context, rawURL string, login delivery.BucketLogin) (*blob.Bucket, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "gs" || u.Host == "" {
		return nil, fmt.Errorf("%q is no Google Cloud Storage bucket's URL, such as gs://example-bucket", rawURL)
	}
	var tokens oauth2.TokenSource
	switch {
	case login.IDToken != nil && g.AccessToken != nil:
		tokens = oauth2.ReuseTokenSource(nil, exchanged{ctx: ctx, settings: *login.IDToken, accessToken: g.AccessToken})
	case login.IDToken != nil:
		return nil, errors.New("the bucket takes an ID token, and this pod can't ask for one")
	case login.Key != "":
		// A service account's key alone: other kinds of credentials name URLs of their own to call.
		config, err := google.JWTConfigFromJSON([]byte(login.Key), gcsScope)
		if err != nil {
			return nil, errors.New("the credentials' key is no service account's key, as Google Cloud gives one in JSON")
		}
		tokens = config.TokenSource(ctx)
	default:
		return nil, errors.New("the root has no credentials to sign in with")
	}
	client, err := gcp.NewHTTPClient(gcp.DefaultTransport(), tokens)
	if err != nil {
		return nil, fmt.Errorf("making the client: %w", err)
	}
	bucket, err := gcsblob.OpenBucket(ctx, client, u.Host, nil)
	if err != nil {
		return nil, fmt.Errorf("opening bucket %s: %w", u.Host, err)
	}
	return bucket, nil
}

// exchanged is the token source of a bucket that takes an ID token: each token is the access token the delivery's
// ID token is exchanged for then.
type exchanged struct {
	// ctx is the pod's: oauth2.TokenSource takes none, and the pod's lasts as long as its client.
	ctx         context.Context
	settings    code.RegistryIDToken
	accessToken func(ctx context.Context, settings code.RegistryIDToken) (string, error)
}

// Token exchanges the delivery's ID token for an access token.
func (e exchanged) Token() (*oauth2.Token, error) {
	accessToken, err := e.accessToken(e.ctx, e.settings)
	if err != nil {
		return nil, fmt.Errorf("signing in with an ID token for %s: %w", e.settings.Audience, err)
	}
	return &oauth2.Token{AccessToken: accessToken, TokenType: "Bearer", Expiry: time.Now().Add(accessTokenLife)}, nil
}
