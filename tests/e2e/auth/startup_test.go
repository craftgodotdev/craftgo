package auth

import (
	"context"
	"strings"
	"testing"

	"github.com/craftgodotdev/craftgo/pkg/server"

	"github.com/craftgodotdev/craftgo/tests/e2e/auth/internal/wiring"
	"github.com/craftgodotdev/craftgo/tests/e2e/auth/svccontext"
)

// wiring.Register refuses a check that is left nil, and names a method that needs it, its decorator
// and the assignment.
func TestWiringRegisterRefusesAnUnassignedCheck(t *testing.T) {
	for _, c := range []struct {
		clear func(*svccontext.Security)
		wants []string
	}{
		{func(s *svccontext.Security) { s.APIKey = nil }, []string{"`@security(apiKey)`", "svcCtx.Security.APIKey is nil", "`svc.Security.APIKey = security.NewAPIKeySecurity("}},
		{func(s *svccontext.Security) { s.Basic = nil }, []string{"Alternatives.PairOrOne has `@security(basic)`", "`svc.Security.Basic = security.NewBasicSecurity("}},
		{func(s *svccontext.Security) { s.FeedKey = nil }, []string{"Alternatives.PairOrOne has `@security(apiKey, feed_key)`", "`svc.Security.FeedKey = security.NewFeedKeySecurity("}},
		{func(s *svccontext.Security) { s.Github = nil }, []string{"Roles.Scoped has `@security(github)`", "`svc.Security.Github = security.NewGithubSecurity("}},
		{func(s *svccontext.Security) { s.Jwt = nil }, []string{"`@security(jwt)`", "`svc.Security.Jwt = security.NewJwtSecurity("}},
		{func(s *svccontext.Security) { s.Opaque = nil }, []string{"Alternatives.TwoBearers has `@security(opaque)`", "`svc.Security.Opaque = security.NewOpaqueSecurity("}},
		{func(s *svccontext.Security) { s.Ops = nil }, []string{"`@security(ops)`", "`svc.Security.Ops = security.NewOpsSecurity("}},
		{func(s *svccontext.Security) { s.Session = nil }, []string{"BothPlaces.EitherOfEach has `@security(session)`", "`svc.Security.Session = security.NewSessionSecurity("}},
		{func(s *svccontext.Security) { s.Sso = nil }, []string{"Schemes.Sso has `@security(sso)`", "`svc.Security.Sso = security.NewSsoSecurity("}},
		{func(s *svccontext.Security) { s.Roles = nil }, []string{"Roles.One has `@roles(Reader)`", "svcCtx.Security.Roles is nil", "`svc.Security.Roles = security.NewRoles("}},
	} {
		svc, _, _ := wiredContext(t)
		c.clear(&svc.Security)
		_, err := wiring.Register(context.Background(), server.New(svc), svc)
		if err == nil {
			t.Errorf("registered without the check of %s", c.wants[0])
			continue
		}
		for _, want := range c.wants {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal does not say %q:\n%v", want, err)
			}
		}
	}
}
