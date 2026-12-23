package deliverer

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/secrets"
)

// noKey is why a delivery to another cluster can't read the kubeconfig: the installation can't open secrets.
const noKey = "this installation has no secrets key to open its secrets with"

// open reaches env's cluster: this installation's own without a cluster, or the one the kubeconfig in the environment's
// cluster secret reaches, which its target reads as a run's job reads its secrets. It answers why it can't when the
// delivery should fail for it, saying so: an installation that delivers a repository into no cluster of its own, a
// secret that is gone or that the target may not read, or a kubeconfig the controller won't use.
func (s *Service) open(ctx context.Context, env Environment) (Target, string, error) {
	if env.Cluster == nil {
		// Only a repository the operator listed delivers into the installation's own cluster, as the account Cobranch
		// makes in the environment's namespace.
		if s.own == nil || !s.own.Lists(env.RepoID) {
			return nil, noCluster, nil
		}
		target, err := s.own.Target(env)
		if err != nil {
			return nil, "", fmt.Errorf("reaching this installation's cluster for target %s: %w", env.Target, err)
		}
		return target, "", nil
	}
	id := *env.Cluster
	if s.clusters == nil || s.secrets == nil {
		return nil, "this installation delivers to no other cluster", nil
	}
	values, err := s.secrets.Receive(ctx, env.TargetID, []uuid.UUID{id})
	var refused *secrets.RefusedError
	switch {
	case errors.As(err, &refused) && refused.Missing:
		return nil, fmt.Sprintf("%s, which holds target %s's kubeconfig, isn't there", refused.Label, env.Target), nil
	case errors.As(err, &refused):
		return nil, fmt.Sprintf("target %s may not read %s, which holds its cluster's kubeconfig: grant it Secret reader on the secret",
			env.Target, refused.Label), nil
	case errors.Is(err, secrets.ErrNoSecretsKey):
		return nil, noKey, nil
	case err != nil:
		return nil, "", fmt.Errorf("reading target %s's kubeconfig: %w", env.Target, err)
	}
	target, err := s.clusters.Open(ctx, values[id].Value)
	switch {
	case errors.Is(err, ErrRefused):
		return nil, fmt.Sprintf("the kubeconfig in %s: %s", values[id].Label, unrefused(err)), nil
	case err != nil:
		return nil, "", fmt.Errorf("opening target %s's cluster: %w", env.Target, err)
	}
	return target, "", nil
}
