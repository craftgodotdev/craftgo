package config

import (
	"strings"
	"testing"
)

func TestSecurityBlock(t *testing.T) {
	cfg, err := loadManifest(t, "")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Security != (Security{}) || cfg.Output.Security != "./internal/security" {
		t.Errorf("defaults: security = %+v, output.security = %q", cfg.Security, cfg.Output.Security)
	}
	cfg, err = loadManifest(t, "output:\n  security: ./auth\nsecurity:\n  enforce: true\n  roles: account.Role\n")
	if err != nil {
		t.Fatal(err)
	}
	if want := (Security{Enforce: true, Roles: "account.Role"}); cfg.Security != want || cfg.Output.Security != "./auth" {
		t.Errorf("security = %+v, output.security = %q", cfg.Security, cfg.Output.Security)
	}
	if len(cfg.Warnings) != 0 {
		t.Errorf("warnings = %q, want none", cfg.Warnings)
	}
}

func TestSecurityKeysAreValidated(t *testing.T) {
	for body, want := range map[string]string{
		"security:\n  enforce: true\n":                             "",
		"security:\n  enforce: false\n":                            "",
		"security:\n  roles: account.Role\n":                       "an @roles is checked only when @security is enforced",
		"security:\n  enforce: false\n  roles: account.Role\n":     "without `security.enforce: true`",
		"security:\n  enforce: true\n  roles: Role\n":              `security.roles "Role" does not name an enum`,
		"security:\n  enforce: true\n  roles: account.\n":          "write it as `package.Enum`",
		"security:\n  enforce: true\n  roles: a.account.Role\n":    "write it as `package.Enum`",
		"security:\n  enforce: true\n  roles: my-account.Role\n":   "write it as `package.Enum`",
		"output:\n  security: ../auth\n":                           "must stay inside the project",
		"output:\n  security: \"-\"\nsecurity:\n  enforce: true\n": `output.security cannot be "-"`,
		"security:\n  enforce: [bearer]\n":                         "cannot unmarshal",
	} {
		_, err := loadManifest(t, body)
		switch {
		case want == "" && err != nil:
			t.Errorf("%q: unexpected error %v", body, err)
		case want != "" && (err == nil || !strings.Contains(err.Error(), want)):
			t.Errorf("%q: err = %v, want %q", body, err, want)
		}
	}
}

// Nothing is written to output.security until @security is enforced, so until
// then a manifest may give its default directory to another key.
func TestSecurityOutputCollidesOnlyWhenEnforced(t *testing.T) {
	const enforce = "security:\n  enforce: true\n"
	for body, want := range map[string]string{
		"output:\n  service: ./internal/security\n":                             `output.service and output.security both write to "internal/security"`,
		"output:\n  security: ./internal/middleware\n":                          `output.middleware and output.security both write to "internal/middleware"`,
		"output:\n  svccontext: ./internal/security/svccontext.go\n":            `output.security and output.svccontext both write to "internal/security"`,
		"events:\n  targets:\n    - lang: go\n      out: ./internal/security\n": `output.security and events.targets[go].out both write to "internal/security"`,
	} {
		if _, err := loadManifest(t, body+enforce); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q enforced: err = %v, want %q", body, err, want)
		}
		if _, err := loadManifest(t, body); err != nil {
			t.Errorf("%q: unexpected error %v", body, err)
		}
	}
}
