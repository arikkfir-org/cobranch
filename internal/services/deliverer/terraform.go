package deliverer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/delivery"
	"cobranch.dev/internal/services/secrets"
)

// Terraform is what a delivery's pod runs of Terraform, as its claim planned it: the image and the command, the
// workspace it selects, the commit whose roots these are, and the roots, in order. An environment keeps the same of
// the last delivery that may have applied there, which a look plans again and a teardown destroys
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery-reconciliation.md, "Terraform
// roots").
type Terraform struct {
	Image     string                   `json:"image"`
	Command   string                   `json:"command"`
	Workspace string                   `json:"workspace"`
	Commit    string                   `json:"commit"`
	Roots     []delivery.TerraformRoot `json:"roots"`
}

// TerraformPod is what a delivery's pod runs of Terraform: `cobranch terraform`, Cobranch's own binary copied into
// the repository's image, beside the Terraform command only that image holds.
type TerraformPod struct {
	// Image is the repository's image, which holds the Terraform command.
	Image string
	// Env is what the Terraform container alone gets: the run, with each root's environment, and where it reports.
	// No other container of the pod sees it.
	Env map[string]string
}

// The variables of a pod's Terraform container, which config.Terraform reads.
const (
	envTerraformRun       = "COBRANCH_TERRAFORM"
	envTerraformReportURL = "COBRANCH_TERRAFORM_REPORT_URL"
	// envIDTokenURL is where the roots ask for the delivery's ID tokens, as a run's COBRANCH_ID_TOKEN_URL.
	envIDTokenURL = "COBRANCH_ID_TOKEN_URL"
)

// terraformPod is the Terraform part of a pod that does action with t's roots for target, reporting to deliveryURL,
// one of the REST API's deliveries, with the values its logs must mask: each root's environment with the secrets it
// names, which the target reads as a run's job reads its own. It answers why it can't when the delivery should fail
// for it: a secret that is gone, or that the target may not read.
func (s *Service) terraformPod(ctx context.Context, env Environment, t Terraform, action delivery.TerraformAction, deliveryURL string) (*TerraformPod, []string, string, error) {
	values, why, err := s.terraformSecrets(ctx, env, t)
	if err != nil || why != "" {
		return nil, nil, why, err
	}
	run := delivery.TerraformRun{Action: action, Command: t.Command, Workspace: t.Workspace, Roots: make([]delivery.TerraformRunRoot, 0, len(t.Roots))}
	var masked []string
	for _, root := range t.Roots {
		runRoot := delivery.TerraformRunRoot{Name: root.Name, Path: root.Path, Vars: root.Vars}
		for name, value := range root.Env {
			if runRoot.Env == nil {
				runRoot.Env = map[string]string{}
			}
			runRoot.Env[name] = value.Value
			if value.SecretID != nil {
				runRoot.Env[name] = string(values[*value.SecretID].Value)
				masked = append(masked, runRoot.Env[name])
			}
		}
		run.Roots = append(run.Roots, runRoot)
	}
	encoded, err := json.Marshal(run)
	if err != nil {
		return nil, nil, "", fmt.Errorf("encoding environment %s's Terraform run: %w", env.ID, err)
	}
	pod := &TerraformPod{Image: t.Image, Env: map[string]string{envTerraformRun: string(encoded), envTerraformReportURL: deliveryURL + "/terraform-roots",
		envIDTokenURL: deliveryURL + "/id-token"}}
	return pod, masked, "", nil
}

// terraformSecrets reads the secrets t's roots name in their environments, as env's target: none without any. It
// answers why it can't when the delivery should fail for it: a secret the default branch's file doesn't grant the
// target's roots among them, whichever commit, look or teardown planned t, since a branch writes both its roots and
// the code they run.
func (s *Service) terraformSecrets(ctx context.Context, env Environment, t Terraform) (map[uuid.UUID]secrets.Received, string, error) {
	var ids []uuid.UUID
	for _, root := range t.Roots {
		for _, value := range root.Env {
			if value.SecretID != nil && !slices.Contains(ids, *value.SecretID) {
				ids = append(ids, *value.SecretID)
			}
		}
	}
	if len(ids) == 0 {
		return nil, "", nil
	}
	if s.secrets == nil {
		return nil, noKey, nil
	}
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	granted, err := s.store.GrantedSecrets(ctx, env.RepoID, env.Target)
	if err != nil {
		return nil, "", fmt.Errorf("reading the secrets target %s's Terraform roots are granted: %w", env.Target, err)
	}
	for _, id := range ids {
		if !slices.Contains(granted, id) {
			return nil, fmt.Sprintf("a Terraform root of target %s names secret %s in its env, which no Terraform root of the default branch's "+
				"/cobranch.yaml names: a delivery hands its roots only the secrets that file names", env.Target, id), nil
		}
	}
	values, err := s.secrets.Receive(ctx, env.TargetID, ids)
	var refused *secrets.RefusedError
	switch {
	case errors.As(err, &refused) && refused.Missing:
		return nil, fmt.Sprintf("%s, which a Terraform root of target %s names in its env, isn't there", refused.Label, env.Target), nil
	case errors.As(err, &refused):
		return nil, fmt.Sprintf("target %s may not read %s, which a Terraform root names in its env: grant it Secret reader on the secret",
			env.Target, refused.Label), nil
	case errors.Is(err, secrets.ErrNoSecretsKey):
		return nil, noKey, nil
	case err != nil:
		return nil, "", fmt.Errorf("reading target %s's Terraform roots' secrets: %w", env.Target, err)
	}
	return values, "", nil
}

// deliveryURL is one of a repository's deliveries at the REST API, as pods reach it.
func (s *Service) deliveryURL(orgSlug, repoSlug string, number int64) string {
	return strings.TrimSuffix(s.settings.RESTURL, "/") + "/v1/orgs/" + url.PathEscape(orgSlug) + "/repos/" + url.PathEscape(repoSlug) +
		"/deliveries/" + strconv.FormatInt(number, 10)
}

// gitURL is a repository at the Git server, as pods clone it.
func (s *Service) gitURL(orgSlug, repoSlug string) string {
	return strings.TrimSuffix(s.settings.GitURL, "/") + "/" + orgSlug + "/" + repoSlug + ".git"
}
