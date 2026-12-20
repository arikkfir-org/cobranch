package delivery

import (
	"fmt"
	"slices"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
)

// GrantedSecrets are the secrets main, the default branch's delivery settings, grants the roots of the target named
// target: those its Terraform roots that the target delivers name in their env. A target main no longer declares
// gets those of the Terraform roots that name no target, or name it, for the teardown of an environment that outlived
// it: what any target the file declares gets, and never a secret of a root kept to other targets. The controller asks
// before it reads a root's secrets, whatever planned the root, so that a plan an environment kept from before main's
// file dropped a secret is handed it no more.
func GrantedSecrets(main code.DeliverySettings, target string) []uuid.UUID {
	t, err := Target(main, target)
	if err != nil {
		t = code.Target{Name: target}
	}
	return secretsOf(rootsOf(main.Roots, t))
}

// secretsOf are the secrets the Terraform roots among served name in their env: what the default branch's file
// grants an environment's roots, when served are the roots that file declares for it.
func secretsOf(served []servedRoot) []uuid.UUID {
	var ids []uuid.UUID
	for _, r := range served {
		if r.Terraform == nil {
			continue
		}
		for _, value := range r.Terraform.Env {
			if value.SecretID != nil && !slices.Contains(ids, *value.SecretID) {
				ids = append(ids, *value.SecretID)
			}
		}
	}
	return ids
}

// ungranted refuses a Terraform root, r, whose env names a secret that is none of granted, those the default branch's
// file names for the environment's Terraform roots. A branch declares its own roots and writes the Terraform code
// they run, while the delivery reads their secrets as the environment's principal: without this a branch could name
// any secret that principal reads, such as its cluster's kubeconfig, and be handed it. It matches the secret alone,
// not the root or the variable that names it, since a branch that may read a secret in one root's process can pass it
// to any other.
func ungranted(r code.Root, granted []uuid.UUID) error {
	if r.Terraform == nil {
		return nil
	}
	names := make([]string, 0, len(r.Terraform.Env))
	for name := range r.Terraform.Env {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if id := r.Terraform.Env[name].SecretID; id != nil && !slices.Contains(granted, *id) {
			return fmt.Errorf("env %s names secret %s, which no Terraform root of the default branch's /cobranch.yaml names: "+
				"a delivery hands its roots only the secrets that file names, so name it there first", name, id)
		}
	}
	return nil
}
