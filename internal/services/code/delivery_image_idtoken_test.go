package code_test

import (
	"strings"

	"cobranch.dev/internal/services/code"
)

// idTokenOptions is an options' image key whose registry takes an ID token, with lines, its idToken key's, each
// indented as that key's value.
func idTokenOptions(lines ...string) string {
	out := "    image:\n      registry: dev.example.com/acme\n      credentials:\n        username: oauth2accesstoken\n        idToken:\n"
	for _, line := range lines {
		out += "          " + line + "\n"
	}
	return out
}

// imageIDTokenCases are TestParseSettingsImage's cases of registries that take an ID token in place of a password.
func imageIDTokenCases() []imageCase {
	api := code.Root{Name: "api", Image: &code.ImageRoot{Source: "ci.example.com/acme/api:${commit.short}", Repository: "api",
		Tags: []string{"${commit.short}", "latest"}}}
	dev := func(o code.ImageOptions) code.DeliverySettings {
		return code.DeliverySettings{Roots: []code.Root{api},
			Targets: []code.Target{{Name: "dev", Branches: []string{"**", "!main"}, EveryRoot: true, Image: &o}}}
	}
	refused := func(name, wantErr string, lines ...string) imageCase {
		return imageCase{name: name, settings: imageFile(idTokenOptions(lines...), imageRoots, imageEnvironments), wantErr: wantErr}
	}
	return []imageCase{
		{name: "a registry that takes an ID token, exchanged for the token's own audience",
			settings: imageFile(idTokenOptions("audience: registry.example.com", "exchange: {url: \"https://sts.example.com/v1/token\"}"), imageRoots, imageEnvironments),
			want: dev(code.ImageOptions{Registry: "dev.example.com/acme", Credentials: &code.RegistryCredentials{
				Username: code.EnvValue{Value: "oauth2accesstoken"}, IDToken: &code.RegistryIDToken{Audience: "registry.example.com",
					Exchange: code.TokenExchange{URL: "https://sts.example.com/v1/token", Audience: "registry.example.com"}}}})},
		{name: "a source that takes an ID token, exchanged for another audience and a scope",
			settings: imageFile("    image:\n      registry: dev.example.com/acme\n      sources:\n        ci.example.com:\n          username: oauth2accesstoken\n"+
				"          idToken:\n            audience: https://pool.example.com/providers/cobranch\n            exchange:\n"+
				"              url: https://sts.example.com/v1/token\n              audience: //pool.example.com/providers/cobranch\n"+
				"              scope: registry:push registry:pull\n", imageRoots, imageEnvironments),
			want: dev(code.ImageOptions{Registry: "dev.example.com/acme", Sources: map[string]code.RegistryCredentials{"ci.example.com": {
				Username: code.EnvValue{Value: "oauth2accesstoken"}, IDToken: &code.RegistryIDToken{Audience: "https://pool.example.com/providers/cobranch",
					Exchange: code.TokenExchange{URL: "https://sts.example.com/v1/token", Audience: "//pool.example.com/providers/cobranch",
						Scope: "registry:push registry:pull"}}}}})},
		{name: "a password beside an ID token", settings: imageFile("    image:\n      registry: dev.example.com\n      credentials:\n        username: a\n"+
			"        password: b\n        idToken: {audience: a, exchange: {url: \"https://sts.example.com\"}}\n", imageRoots, imageEnvironments),
			wantErr: "/cobranch.yaml: line 8: credentials takes a password or an idToken, not both"},
		refused("an ID token without an exchange", "/cobranch.yaml: line 8: credentials's idToken needs an audience and an exchange",
			"audience: registry.example.com"),
		refused("an ID token without an audience", "/cobranch.yaml: line 8: credentials's idToken needs an audience and an exchange",
			"exchange: {url: \"https://sts.example.com\"}"),
		refused("an audience too long", "/cobranch.yaml: line 8: credentials's idToken's audience must be a string of 255 characters at most",
			"audience: "+strings.Repeat("a", 256), "exchange: {url: \"https://sts.example.com\"}"),
		refused("an exchange without a url", "/cobranch.yaml: line 9: credentials's idToken's exchange needs a url",
			"audience: a", "exchange: {scope: registry}"),
		refused("an exchange over plain HTTP",
			"/cobranch.yaml: line 9: credentials's idToken's exchange's url must be an https URL, such as https://sts.example.com/v1/token",
			"audience: a", "exchange: {url: \"http://sts.example.com/token\"}"),
		refused("an exchange whose url holds credentials",
			"/cobranch.yaml: line 9: credentials's idToken's exchange's url must be an https URL, such as https://sts.example.com/v1/token",
			"audience: a", "exchange: {url: \"https://user:pass@sts.example.com/token\"}"),
		refused("an exchange with an unknown key", `/cobranch.yaml: line 9: credentials's idToken's exchange takes no "resource"`,
			"audience: a", "exchange: {url: \"https://sts.example.com\", resource: b}"),
		refused("an ID token with an unknown key", `/cobranch.yaml: line 9: credentials's idToken takes no "subject"`,
			"audience: a", "subject: b", "exchange: {url: \"https://sts.example.com\"}"),
	}
}
