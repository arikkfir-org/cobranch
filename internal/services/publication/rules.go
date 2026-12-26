package publication

import (
	"regexp"

	"cobranch.dev/internal/services/auth"
)

// Rule is a pattern of a well-known kind of credential: its name, which a finding names, the keywords one always
// holds, which the scanner looks for before it runs the pattern, the pattern itself, and, where the credential carries
// one, a check of its checksum that tells a real one from text of the same shape.
type Rule struct {
	Name     string
	Keywords []string
	Pattern  *regexp.Regexp
	Valid    func(match string) bool
}

// cobranchPrefixes are the prefixes of Cobranch's own secrets, which carry a checksum (auth.NewSecret).
var cobranchPrefixes = []string{auth.PrefixSession, auth.PrefixAPIKey, auth.PrefixPersonalToken, auth.PrefixRunToken, auth.PrefixTaskToken,
	auth.PrefixDeliveryToken, auth.PrefixOAuthAccess, auth.PrefixOAuthRefresh, auth.PrefixWebhookSecret, auth.PrefixGitCredential,
	auth.PrefixFileUpload}

// validCobranchSecret reports whether match is one of Cobranch's own secrets, its checksum included.
func validCobranchSecret(match string) bool {
	for _, prefix := range cobranchPrefixes {
		if auth.ValidSecret(prefix, match) {
			return true
		}
	}
	return false
}

// Rules are the credential patterns every check searches for: those that rarely match anything else, so that a person
// reads few findings that are no secret. The organization's own stored secrets are searched for by value besides.
var Rules = []Rule{
	{Name: "cobranch-token", Keywords: cobranchPrefixes, Pattern: regexp.MustCompile(`\bcb[skpradofwg]_[0-9A-Za-z]{49}\b`), Valid: validCobranchSecret},
	{Name: "private-key", Keywords: []string{"PRIVATE KEY"}, Pattern: regexp.MustCompile(`-----BEGIN[ A-Z0-9_-]{0,100}PRIVATE KEY(?: BLOCK)?-----`)},
	{Name: "aws-access-key-id", Keywords: []string{"AKIA", "ASIA", "ABIA", "ACCA"}, Pattern: regexp.MustCompile(`\b(?:AKIA|ASIA|ABIA|ACCA)[A-Z0-9]{16}\b`)},
	{Name: "github-token", Keywords: []string{"ghp_", "gho_", "ghu_", "ghs_", "ghr_"}, Pattern: regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{36,255}\b`)},
	{Name: "github-fine-grained-token", Keywords: []string{"github_pat_"}, Pattern: regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{82}\b`)},
	{Name: "gitlab-token", Keywords: []string{"glpat-"}, Pattern: regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}`)},
	{Name: "google-api-key", Keywords: []string{"AIza"}, Pattern: regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`)},
	{Name: "slack-token", Keywords: []string{"xoxb-", "xoxa-", "xoxp-", "xoxr-", "xoxs-"}, Pattern: regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}`)},
	{Name: "slack-webhook", Keywords: []string{"hooks.slack.com"}, Pattern: regexp.MustCompile(`https://hooks[.]slack[.]com/(?:services|workflows|triggers)/[A-Za-z0-9+/]{20,}`)},
	{Name: "stripe-secret-key", Keywords: []string{"sk_live_", "rk_live_"}, Pattern: regexp.MustCompile(`\b[sr]k_live_[0-9a-zA-Z]{24,}\b`)},
	{Name: "anthropic-api-key", Keywords: []string{"sk-ant-"}, Pattern: regexp.MustCompile(`\bsk-ant-(?:api|admin)\d{2}-[A-Za-z0-9_-]{80,}`)},
	{Name: "openai-api-key", Keywords: []string{"T3BlbkFJ"}, Pattern: regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}T3BlbkFJ[A-Za-z0-9_-]{20,}`)},
	{Name: "npm-token", Keywords: []string{"npm_"}, Pattern: regexp.MustCompile(`\bnpm_[A-Za-z0-9]{36}\b`)},
	{Name: "pypi-token", Keywords: []string{"pypi-AgEIcHlwaS5vcmc"}, Pattern: regexp.MustCompile(`pypi-AgEIcHlwaS5vcmc[A-Za-z0-9_-]{50,}`)},
	{Name: "sendgrid-api-key", Keywords: []string{"SG."}, Pattern: regexp.MustCompile(`\bSG\.[A-Za-z0-9_-]{22}\.[A-Za-z0-9_-]{43}\b`)},
	{Name: "digitalocean-token", Keywords: []string{"dop_v1_", "doo_v1_", "dor_v1_"}, Pattern: regexp.MustCompile(`\bdo[opr]_v1_[a-f0-9]{64}\b`)},
	{Name: "hashicorp-vault-token", Keywords: []string{"hvs.", "hvb."}, Pattern: regexp.MustCompile(`\bhv[sb]\.[A-Za-z0-9_-]{90,}`)},
	{Name: "azure-storage-key", Keywords: []string{"AccountKey="}, Pattern: regexp.MustCompile(`AccountKey=[A-Za-z0-9+/]{86}==`)},
}
